#!/usr/bin/env bash
# image-gates.sh builds one image of a repository locally from the files of its checked-out commit, scans it
# once for vulnerabilities, licences and secrets, writes its CycloneDX SBOM, proves the image's user can
# write each folder the caller names, runs the caller's one extra check, and saves the image only when every
# gate passed.
#
# Usage: image-gates.sh <repository> '{"name":..,"dockerfile":..,"context":..[,"platform":..][,"build-args":{..}][,"writable-paths":[..]][,"push":false]}' <out dir>
#        image-gates.sh <repository> '{"name":..,"image":..[,"writable-paths":[..]][,"push":false]}' <out dir>
#
#   image           an image already in the local store, judged where it stands with no build
#   build-args      an object of build arguments, each name a shell variable name
#   writable-paths  folders, absolute or relative to the image's working directory, its user must be able to
#                   write; the image must hold the test command the check runs
#   push            false judges the image and saves no tarball, so a later push leaves it out
#
#   EXTRA_CHECK                a script in the repository run with the local image reference; non-zero fails
#                              the gate
#   REFUSE_FIXABLE_EXCEPTIONS  true refuses an exception for a vulnerability that has a fixed version
#   JUDGE_AGAINST_BASE         true, with SCAN_RANGE as <base>..<head>, builds and scans the image from the
#                              base commit too; a finding a third-party binary, the operating system, a file
#                              the build downloaded with ADD --checksum, or the layers of a digest-pinned base
#                              image another project publishes held there is recorded without stopping, while
#                              the repository's own Go binaries, any other package of no shown origin, a
#                              prebuilt image and an image taking build-args stay strict
#   REGISTRY, SIGNER_IDENTITY, DEFAULT_BRANCH, GITHUB_REPOSITORY
#                              where the repository publishes its images, the identity this template signs them
#                              as, the branch it publishes from and its name; with all four, a base commit
#                              that no longer builds is judged by the image it published, when that image's
#                              signature proves the commit built it
#   GITHUB_REPOSITORY_OWNER    the owner whose base images count as the repository's own
#
#   exit 0  every gate passed, and <out>/<name>.cdx.json is written, with <out>/<name>.tar unless push is false
#   exit 1  a gate failed, the image's name points at another image than the one scanned, or a stored file's
#           digest cannot be recorded, each named, and no tarball is written
#   exit 2  the image description cannot be read, or names a build argument, file or folder it may not
#
# <out>/<name>.base-images.json lists each base image the build pulled with the digest a registry served it
# under, as {"<name>": [{"reference": .., "digest": ..}]}. Reading it never fails the gate.
#
# <out>/<name>.stored-digests.json holds the sha256 of the image tarball and of the SBOM, as
# {"<name>": {"image": "sha256:..", "sbom": "sha256:.."}}, with no image where no tarball is saved.
#
# Why this exists. No image that failed a gate reaches a registry: ci-go.yml's push job pushes only the
# tarball saved here, once it matches the digest recorded here. The build sees no .git folder, so a COPY of
# everything ships no history.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

# buildkit names a base the runner already held by its top layer's chain id, so the registry digest is read
# back from the local image; an image whose digest cannot be told is left out rather than listed wrong.
registry_digest() {
  local inspect chain layer repo digest
  inspect="$(docker image inspect "$1" 2>/dev/null)" || { printf '%s' "$2"; return; }
  if jq -e --arg d "$2" 'any(.[0].RepoDigests[]?; endswith("@" + $d))' <<<"$inspect" >/dev/null 2>&1; then
    printf '%s' "$2"
    return
  fi
  chain=""
  while read -r layer; do
    if [ -z "$chain" ]; then chain="$layer"; else chain="sha256:$(printf '%s %s' "$chain" "$layer" | sha256sum | cut -d' ' -f1)"; fi
  done < <(jq -r '.[0].RootFS.Layers[]?' <<<"$inspect" 2>/dev/null)
  if [ "$chain" != "$2" ]; then
    echo "$1 on the runner no longer holds the layers the build named, so the record leaves it out" >&2
    return
  fi
  repo="${1%%@*}"
  [[ "${repo##*/}" == *:* ]] && repo="${repo%:*}"
  digest="$(jq -r --arg repo "$repo" '
    def short: sub("^docker\\.io/"; "") | sub("^library/"; "");
    [.[0].RepoDigests[]? | select((split("@")[0] | short) == ($repo | short)) | split("@")[1]] | first // empty' <<<"$inspect" 2>/dev/null)"
  [ -n "$digest" ] || echo "$1 came from the runner's own image store, which holds no registry digest, so the record leaves it out" >&2
  printf '%s' "$digest"
}

# record_base_images lists the image each FROM line pulled from the provenance docker build wrote, leaving
# out the Dockerfile frontend, and prints [] when the metadata cannot be read.
record_base_images() {
  local metadata="$1" list resolved='[]' reference digest
  if [ ! -s "$metadata" ]; then
    echo "docker build wrote no metadata, so the build records no base image" >&2
    echo '[]'
    return
  fi
  if ! list="$(jq -c '
    def short: sub("@sha256:[0-9a-f]+$"; "") | sub("^docker\\.io/"; "") | sub("^library/"; "");
    (.["buildx.build.provenance"] // {}) as $p
    | (if ($p.invocation.parameters.frontend // "") == "gateway.v0" then ($p.invocation.parameters.args.source // "" | short) else "" end) as $frontend
    | [ ($p.materials // [])[]
        | select((.uri | type) == "string" and (.uri | startswith("pkg:docker/")))
        | (.uri | ltrimstr("pkg:docker/") | split("?")) as [$path, $query]
        | ($path | gsub("%3[Aa]"; ":") | split("@")) as [$name, $version]
        | (($query // "") | split("&") | map(select(startswith("digest="))) | (first // "") | ltrimstr("digest=")) as $pinned
        | {reference: (if $version then $name + ":" + $version + (if $pinned != "" then "@" + $pinned else "" end)
                       elif $pinned != "" then $name + "@" + $pinned else $name end),
           digest: ("sha256:" + ((.digest.sha256 // "") | tostring))}
        | select(.digest | test("^sha256:[0-9a-f]{64}$"))
        | select($frontend == "" or (.reference | short) != $frontend) ]
    | .[:64]' "$metadata" 2>&1)" || [[ "$list" != \[* ]]; then
    echo "the build's metadata could not be read: ${list:0:300}" >&2
    echo '[]'
    return
  fi
  while IFS=$'\t' read -r reference digest; do
    [ -n "$reference" ] || continue
    digest="$(registry_digest "$reference" "$digest")"
    [[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]] || continue
    resolved="$(jq -c --arg r "$reference" --arg d "$digest" '. + [{reference: $r, digest: $d}]' <<<"$resolved")"
  done < <(jq -r '.[] | [.reference, .digest] | @tsv' <<<"$list" 2>/dev/null)
  echo "$resolved"
}

# names_owner succeeds when any part of the image path <repo> is <owner>, since a mirror or proxy path keeps the
# owner's name somewhere after its own prefix.
names_owner() {
  local part parts
  IFS=/ read -ra parts <<<"${1,,}"
  for part in "${parts[@]}"; do
    [ "$part" != "$2" ] || return 0
  done
  return 1
}

# remote_adds_pinned succeeds when every ADD of <dockerfile> that may fetch a URL, a variable source included, pins
# it with --checksum, and fails on a changed escape character, under which it would join continuation lines wrongly.
remote_adds_pinned() {
  local unpinned
  ! grep -qiE '^#[[:space:]]*escape[[:space:]]*=' "$1" || return 1
  unpinned=$(awk '
    { if (sub(/\\[ \t]*$/, "")) { line = line $0 " "; next } line = line $0 }
    toupper(line) ~ /^[ \t]*ADD[ \t]/ && line ~ /(:\/\/|git@|\$)/ && line !~ /(^|[ \t])--checksum=sha256:/ { n++ }
    { line = "" }
    END { print n + 0 }
  ' "$1") || return 1
  [ "$unpinned" = 0 ]
}

# pinned_downloads sets DOWNLOADS to the sha256 of each URL not naming the repository's owner that the build of
# <dockerfile> fetched, read from the provenance in <metadata>, or to none, saying why, while an ADD fetches unpinned.
pinned_downloads() {
  local name="$1" dockerfile="$2" metadata="$3" owner="${GITHUB_REPOSITORY_OWNER:-}" list uri sum
  DOWNLOADS=()
  if ! jq -e '."buildx.build.provenance" | type == "object"' "$metadata" > /dev/null; then
    echo "$name: the build recorded no provenance, so no download counts as another project's"
    return 0
  fi
  if ! list=$(jq -r '."buildx.build.provenance".materials[]? | select((.uri | type) == "string" and (.uri | test("^https?://")))
    | [.uri, (.digest.sha256 // "" | tostring)] | @tsv' "$metadata"); then
    echo "$name: the build's provenance cannot be read, so no download counts as another project's"
    return 0
  fi
  [ -n "$list" ] || return 0
  if [ -z "$owner" ]; then
    echo "$name: GITHUB_REPOSITORY_OWNER is not set, so no download counts as another project's"
    return 0
  fi
  if ! remote_adds_pinned "$dockerfile"; then
    echo "$name: the Dockerfile fetches a URL with ADD that pins no checksum, or changes its escape character, so no download counts as another project's"
    return 0
  fi
  while IFS=$'\t' read -r uri sum; do
    [[ "$sum" =~ ^[0-9a-f]{64}$ ]] || continue
    # A host such as <owner>.github.io names the owner as one of its labels.
    if names_owner "${uri//./\/}" "${owner,,}"; then
      echo "$name: $uri names the repository owner, so a file downloaded from it counts as the owner's own"
      continue
    fi
    DOWNLOADS+=("$sum")
  done <<<"$list"
}

# downloaded_files prints each path of <targets> whose bytes in the image <ref> match one of DOWNLOADS, so a file
# changed after its download is none.
downloaded_files() {
  local ref="$1" targets="$2" out cid target sum failed=0
  local -A pinned=()
  [ "${#DOWNLOADS[@]}" -gt 0 ] && [ -n "$targets" ] || return 0
  for sum in "${DOWNLOADS[@]}"; do
    pinned[$sum]=1
  done
  if ! out=$(docker create --pull never "$ref" none 2>&1); then
    echo "no container could be made from $ref to read its files, so none of them counts as a download: $out" >&2
    return 0
  fi
  cid=$(tail -n 1 <<<"$out")
  while IFS= read -r target; do
    if ! sum=$(docker cp "$cid:/$target" - 2>/dev/null | tar -xO 2>/dev/null | sha256sum | cut -d' ' -f1); then
      failed=$((failed + 1))
      continue
    fi
    if [ -n "$sum" ] && [ -n "${pinned[$sum]:-}" ]; then
      printf '%s\n' "$target"
    fi
  done <<<"$targets"
  if [ "$failed" -gt 0 ]; then
    echo "$failed file(s) could not be copied out of $ref, so none of them counts as a download" >&2
  fi
  docker rm "$cid" > /dev/null 2>&1 || echo "the container $cid made to read the image's files could not be removed" >&2
}

# downloads_at_both prints each file Trivy reports in the base commit's image <ref> that is a pinned download in it
# and in HEAD_IMAGE, whose pinned downloads are HEAD_DOWNLOADS.
downloads_at_both() {
  local name="$1" ref="$2" dockerfile="$3" work="$4" all targets base_files
  local -a listed=()
  [ "${#HEAD_DOWNLOADS[@]}" -gt 0 ] || return 0
  if ! all=$(jq -r '[.Results[]? | .Target | select(type == "string" and contains("/"))] | unique | .[]' "$work/trivy.json"); then
    echo "$name: the files Trivy reported at the base commit cannot be read, so no download counts as another project's" >&2
    return 0
  fi
  [ -n "$all" ] || return 0
  mapfile -t listed <<<"$all"
  if [ "${#listed[@]}" -gt "$MAX_DOWNLOAD_CHECKS" ]; then
    echo "$name: $((${#listed[@]} - MAX_DOWNLOAD_CHECKS)) of the ${#listed[@]} files Trivy reported at the base commit are past the $MAX_DOWNLOAD_CHECKS checked for a download, so they stay strict" >&2
  fi
  targets=$(printf '%s\n' "${listed[@]:0:MAX_DOWNLOAD_CHECKS}")
  pinned_downloads "$name at the base commit" "$dockerfile" "$work/metadata.json" >&2
  base_files=$(downloaded_files "$ref" "$targets")
  DOWNLOADS=("${HEAD_DOWNLOADS[@]}")
  downloaded_files "$HEAD_IMAGE" "$base_files"
}

# base_layers prints the layers of the base image <ref>, first pulling it for <platform> when the store lacks it, since
# BuildKit keeps the base images a build pulls out of the store docker image inspect reads.
base_layers() {
  local ref="$1" platform="$2" pull=(docker pull)
  if ! docker image inspect "$ref" > /dev/null 2>&1; then
    [ -z "$platform" ] || pull+=(--platform "$platform")
    "${pull[@]}" "$ref" > /dev/null 2>&1 || return 1
  fi
  docker image inspect "$ref" 2>/dev/null | jq -ce '.[0].RootFS.Layers | select(type == "array" and length > 0)' 2>/dev/null
}

# third_party_layers sets LAYERS to the longest run of layers <ref> starts with from a digest-pinned base image in
# <list> that another project publishes, adding none for the owner's image, a tag-only one or unreadable layers.
third_party_layers() {
  local name="$1" ref="$2" list="$3" inspect image platform layers reference digest repo best='[]' from=""
  local owner="${GITHUB_REPOSITORY_OWNER:-}"
  owner="${owner,,}"
  LAYERS=()
  if [ -z "$owner" ]; then
    echo "$name: GITHUB_REPOSITORY_OWNER is not set, so no base image counts as another project's"
    return 0
  fi
  if ! inspect=$(docker image inspect "$ref" 2>/dev/null) ||
    ! image=$(jq -ce '.[0].RootFS.Layers | select(type == "array" and length > 0)' <<<"$inspect" 2>/dev/null); then
    echo "$name: the layers of $ref cannot be read, so no base image counts as another project's"
    return 0
  fi
  platform=$(jq -r '.[0] | select(.Os and .Architecture) | [.Os, .Architecture, (.Variant // "" | select(. != ""))] | join("/")' <<<"$inspect" 2>/dev/null)
  while IFS=$'\t' read -r reference digest; do
    [ -n "$reference" ] || continue
    if [[ "$reference" != *@sha256:* ]]; then
      echo "$name: $reference is not pinned by its digest, so its layers stay strict"
      continue
    fi
    repo="${reference%%@*}"
    [[ "${repo##*/}" == *:* ]] && repo="${repo%:*}"
    if [[ "$repo" == */* ]] && names_owner "$repo" "$owner"; then
      echo "$name: $reference is the repository owner's own, so its layers stay strict"
      continue
    fi
    if ! layers=$(base_layers "$repo@$digest" "$platform"); then
      echo "$name: the layers of $reference cannot be read, so they stay strict"
      continue
    fi
    if jq -en --argjson image "$image" --argjson base "$layers" --argjson best "$best" \
      '$image[:($base | length)] == $base and ($base | length) > ($best | length)' > /dev/null 2>&1; then
      best=$layers from=$reference
    fi
  done < <(jq -r '.[]? | [.reference, .digest] | @tsv' <<<"$list" 2>/dev/null)
  if [ -z "$from" ]; then
    echo "$name: no base image the build pulled starts this image and comes from another project, so a package of no other shown origin stays strict"
    return 0
  fi
  mapfile -t LAYERS < <(jq -r '.[]' <<<"$best")
  echo "$name: the image starts with the ${#LAYERS[@]} layer(s) of $from, which another project publishes"
}

# workflow_files writes the workflow files of <commit> to <folder> byte for byte, since a checkout writes them by the
# git attributes of the tree under test, and fails on a link, whose content is only the path it leads to.
workflow_files() {
  local repo="$1" commit="$2" folder="$3" entries=() entry mode blob
  mkdir -p "$folder" && mapfile -d '' entries < <(git -C "$repo" ls-tree -z "$commit:.github/workflows") && wait "$!" || return 1
  for entry in "${entries[@]}"; do
    read -r mode _ blob <<<"${entry%%$'\t'*}"
    case "$mode" in
      100644 | 100755) ;;
      040000) continue ;; # GitHub reads no workflow from a folder below this one
      *) return 1 ;;
    esac
    git -C "$repo" cat-file blob "$blob" > "$folder/${entry#*$'\t'}" || return 1
  done
}

# published_base sets PUBLISHED to the image the base commit published, by digest, and fails unless its signature proves
# that a push of that commit to this repository's default branch ran this template, which built the commit itself.
published_base() {
  local repo="$1" name="$2" base="$3" work="$4" crane cosign
  if ! workflow_files "$repo" "$base" "$work/workflows"; then
    echo "$name: the base commit's workflow files cannot all be read as regular files, so no image it published can be proven"
    return 1
  fi
  crane=$(template_tool crane) && cosign=$(template_tool cosign) || return 1
  securitygate published-base -crane "$crane" -cosign "$cosign" -files "$work/workflows" \
    -registry "${REGISTRY:-}" -name "$name" -commit "$base" \
    -template "${SIGNER_IDENTITY:-}" -issuer "$SIGNER_ISSUER" \
    -repository "${GITHUB_REPOSITORY:-}" -branch "${DEFAULT_BRANCH:-}" > "$work/published" || return 1
  PUBLISHED=$(< "$work/published")
}

# against_base fills BASELINE with the judge flags that carry what a third-party artifact held in the same image built
# from the base commit, or in the one that commit published when it no longer builds, and HEAD_LAYERS with the head's
# layers of another project's base image, or leaves BASELINE empty on any failure.
against_base() {
  local repo="$1" base="$2" name="$3" dockerfile="$4" context="$5" trivy="$6" work="$7" modules module layer rc=0
  shift 7
  local ref="block-kit-ci/$name:base" base_layers=() downloaded="" file PUBLISHED="" from=()
  BASELINE=()
  if ! mkdir -p "$work"; then
    echo "$name: no folder for the base commit's files, so every finding is judged as new"
    return 0
  fi
  if ! commit_files "$repo" "$work" "$base"; then
    echo "$name: the base commit's files cannot be read, so every finding is judged as new"
    return 0
  fi
  if [ ! -f "$work/tree/$dockerfile" ]; then
    echo "$name: the base commit holds no $dockerfile, so the image is new and every finding is judged as new"
    return 0
  fi
  if ! BUILDX_METADATA_PROVENANCE=min docker build --load -f "$work/tree/$dockerfile" -t "$ref" --metadata-file "$work/metadata.json" \
    "$@" "$work/tree/$context" > "$work/build.log" 2>&1; then
    tail -n 40 "$work/build.log"
    if ! published_base "$repo" "$name" "$base" "$work"; then
      echo "$name: the image did not build from the base commit, so every finding is judged as new"
      return 0
    fi
    ref=$PUBLISHED from=(--image-src remote)
    echo "$name: the base commit published $ref and its signature proves that commit, so the image is judged against that one"
    # Only a build records which base image and which downloads it took.
    echo "$name: a package whose origin shows only in the base image's layers or in a pinned download stays strict"
  elif [ "${#HEAD_LAYERS[@]}" -gt 0 ]; then
    third_party_layers "$name at the base commit" "$ref" "$(record_base_images "$work/metadata.json")"
    base_layers=("${LAYERS[@]}")
  fi
  "$trivy" image --config "" --ignorefile "" --secret-config "" --scanners vuln,license,secret --list-all-pkgs \
    --format json --output "$work/trivy.json" "${from[@]}" "$ref" || rc=$?
  if [ -z "$PUBLISHED" ]; then
    [ "$rc" -ne 0 ] || downloaded=$(downloads_at_both "$name" "$ref" "$work/tree/$dockerfile" "$work")
    docker image rm "$ref" > /dev/null 2>&1 || echo "$name: the image built from the base commit could not be removed" >&2
  fi
  if [ "$rc" -ne 0 ]; then
    echo "$name: Trivy exited $rc on the image built from the base commit, so every finding is judged as new"
    return 0
  fi
  judge_base trivy-image "$work/trivy.json" "$work/base.findings.json" || return 0
  if ! modules=$(go_modules "$repo" HEAD && go_modules "$repo" "$base"); then
    echo "$name: the Go modules the repository builds cannot be read, so every finding is judged as new"
    return 0
  fi
  # Without a go.mod nothing tells the repository's own binaries from another project's.
  if [ -z "$modules" ]; then
    echo "$name: the repository declares no Go module, so every finding is judged as new"
    return 0
  fi
  modules=$(sort -u <<<"$modules")
  BASELINE=(-baseline "$work/base.findings.json")
  while IFS= read -r module; do
    [ -z "$module" ] || BASELINE+=(-own-module "$module")
  done <<<"$modules"
  echo "$name: a finding a third-party binary or the operating system held in the image built from the base commit $base is recorded without stopping; the binaries of the $(((${#BASELINE[@]} - 2) / 2)) Go module(s) the repository declares stay strict"
  if [ -n "${GITHUB_REPOSITORY_OWNER:-}" ]; then
    BASELINE+=(-owner "${GITHUB_REPOSITORY_OWNER,,}")
    echo "$name: the binaries of a Go module whose path names the owner ${GITHUB_REPOSITORY_OWNER,,} stay strict"
  fi
  # A package of no other shown origin is carried only from another project's base image layers at both commits.
  if [ "${#base_layers[@]}" -gt 0 ]; then
    for layer in "${HEAD_LAYERS[@]}" "${base_layers[@]}"; do
      BASELINE+=(-third-party-layer "$layer")
    done
    echo "$name: a finding the layers of another project's base image held at both commits is recorded without stopping"
  fi
  # A file of no other shown origin is carried only when it is a pinned download at both commits.
  while IFS= read -r file; do
    [ -n "$file" ] || continue
    BASELINE+=(-downloaded-file "$file")
    echo "$name: $file is a download pinned by its checksum at both commits, so a finding it held at the base commit is recorded without stopping"
  done <<<"$downloaded"
}

# A folder name with no .. and no leading dash stays where the caller named it and reads as no option of test.
readonly WRITABLE_PATH='^/?[A-Za-z0-9._][A-Za-z0-9._-]*(/[A-Za-z0-9._][A-Za-z0-9._-]*)*$'

# Each file checked for a download is copied out of both images, so the count bounds the gate's time.
readonly MAX_DOWNLOAD_CHECKS=200

# image_id prints the id of the image a reference names, or nothing when the local store holds none.
image_id() {
  docker image inspect --format '{{.Id}}' "$1"
}

main() {
  [ "$#" -eq 3 ] || { echo "Usage: image-gates.sh <repository> <image json> <out dir>" >&2; exit 2; }
  local repo spec="$2" out="$3" name dockerfile="" context="" prebuilt="" push platform trivy ref status=0 key value path
  repo=$(cd "$1" && pwd) || exit 2
  mkdir -p "$out" && out=$(cd "$out" && pwd) || exit 2
  if ! name=$(jq -er '.name | select(test("^[a-z0-9][a-z0-9._-]*$"))' <<<"$spec"); then
    echo "ERROR: $spec names no image with a lowercase name" >&2
    exit 2
  fi
  if ! push=$(jq -er 'if has("push") then .push else true end | select(type == "boolean") | tostring' <<<"$spec"); then
    echo "ERROR: $name: push must be true or false" >&2
    exit 2
  fi
  if jq -e 'has("image")' <<<"$spec" >/dev/null 2>&1; then
    # A reference starting with a dash would reach trivy and docker as an option.
    if ! prebuilt=$(jq -er '.image | select(type == "string" and test("^[A-Za-z0-9][A-Za-z0-9._/:@-]*$"))' <<<"$spec"); then
      echo "ERROR: $name: the image $(jq -c '.image' <<<"$spec") is no image reference" >&2
      exit 2
    fi
  elif ! dockerfile=$(jq -er '.dockerfile' <<<"$spec") || ! context=$(jq -er '.context' <<<"$spec"); then
    echo "ERROR: $spec names no image with a lowercase name, a dockerfile and a context" >&2
    exit 2
  fi
  if [[ $dockerfile/$context == *..* ]]; then
    echo "ERROR: $name: the dockerfile \"$dockerfile\" or the context \"$context\" holds .., which could leave the repository" >&2
    exit 2
  fi
  if ! jq -e '(.["build-args"] // {} | type == "object" and all(.[]; type == "string"))
              and (.["writable-paths"] // [] | type == "array" and all(.[]; type == "string"))' <<<"$spec" >/dev/null; then
    echo "ERROR: $name: build-args must be an object of strings and writable-paths a list of strings" >&2
    exit 2
  fi
  platform=$(jq -r '.platform // ""' <<<"$spec")
  ref="block-kit-ci/$name:${GITHUB_SHA:-local}"
  local build=() writable=() files base
  [ -z "$platform" ] || build+=(--platform "$platform")
  while IFS= read -r -d '' key && IFS= read -r -d '' value; do
    if [[ ! $key =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]]; then
      echo "ERROR: $name: the build argument \"$key\" is no variable name" >&2
      exit 2
    fi
    build+=(--build-arg "$key=$value")
  done < <(jq -j '.["build-args"] // {} | to_entries[] | .key, "\u0000", .value, "\u0000"' <<<"$spec")
  while IFS= read -r -d '' path; do
    if [[ ! $path =~ $WRITABLE_PATH || $path == *..* ]]; then
      echo "ERROR: $name: the writable path \"$path\" is no folder name without .. or a leading dash" >&2
      exit 2
    fi
    writable+=("$path")
  done < <(jq -j '.["writable-paths"] // [] | .[] | ., "\u0000"' <<<"$spec")
  local record="$out/$name.stored-digests.json"
  rm -f "$out/$name.metadata.json" "$out/$name.tar" "$record"
  trivy=$(template_tool trivy) || exit 1
  BASELINE=()
  if [ -n "$prebuilt" ]; then
    ref=$prebuilt
    # The job that built the image knows its base images; this gate saw no build to read them from.
    echo "{\"$name\":[]}" > "$out/$name.base-images.json"
    [ "${JUDGE_AGAINST_BASE:-false}" != true ] || echo "$name: a prebuilt image has no base commit build to judge against, so every finding is judged as new"
  else
    files=$(mktemp -d) || exit 1
    trap 'rm -rf "$files"' EXIT
    if ! commit_files "$repo" "$files"; then
      echo "FAIL: $name: the commit's files cannot be read"
      exit 1
    fi
    if ! BUILDX_METADATA_PROVENANCE=min docker build --load -f "$files/tree/$dockerfile" -t "$ref" --metadata-file "$out/$name.metadata.json" \
      "${build[@]}" "$files/tree/$context"; then
      echo "FAIL: $name: the image did not build"
      exit 1
    fi
    jq -cn --arg n "$name" --argjson l "$(record_base_images "$out/$name.metadata.json")" '{($n): $l}' > "$out/$name.base-images.json" \
      || { echo "$name: the base-image record could not be written, so it lists none" >&2; echo "{\"$name\":[]}" > "$out/$name.base-images.json"; }
    base=""
    if [ "${JUDGE_AGAINST_BASE:-false}" = true ]; then
      # The arguments come from the caller's workflow at the head, so the base would build what the head builds.
      if jq -e '.["build-args"] // {} | length > 0' <<<"$spec" > /dev/null; then
        echo "$name: the image takes build-args, which the base commit's build would take from this change too, so every finding is judged as new"
      else
        base=$(base_commit "$repo")
      fi
    fi
    HEAD_LAYERS=() HEAD_DOWNLOADS=() HEAD_IMAGE=$ref
    if [ -n "$base" ]; then
      third_party_layers "$name" "$ref" "$(jq -c --arg n "$name" '.[$n] // []' "$out/$name.base-images.json" 2>/dev/null)"
      HEAD_LAYERS=("${LAYERS[@]}")
      pinned_downloads "$name" "$files/tree/$dockerfile" "$out/$name.metadata.json"
      HEAD_DOWNLOADS=("${DOWNLOADS[@]}")
    fi
    [ -z "$base" ] || against_base "$repo" "$base" "$name" "$dockerfile" "$context" "$trivy" "$files/base" "${build[@]}"
  fi
  local report="$out/$name.trivy.json" sbom="$out/$name.cdx.json" rc=0 scanned now image_digest="" sbom_digest=""
  rm -f "$report" "$sbom"
  scanned=$(image_id "$ref")
  if [ -z "$scanned" ]; then
    echo "FAIL: $name: the id of $ref cannot be read, so what is saved cannot be proven to be what was scanned"
    status=1
  fi
  "$trivy" image --config "" --ignorefile "" --secret-config "" --scanners vuln,license,secret --list-all-pkgs \
    --format json --output "$report" "$ref" || rc=$?
  judge_scan trivy-image "$report" "$out" "$repo" -1 "$rc" -image "$name" "${BASELINE[@]}" || status=1
  [ ! -f "$out/trivy-image.findings.json" ] || mv "$out/trivy-image.findings.json" "$out/$name.trivy-image.findings.json"
  "$trivy" convert --config "" --ignorefile "" --format cyclonedx --output "$sbom" "$report"
  if ! jq -e '.bomFormat == "CycloneDX"' "$sbom" >/dev/null 2>&1; then
    echo "FAIL: $name: the CycloneDX SBOM is empty or unreadable"
    status=1
  fi
  # The extra check below is caller code that could change the SBOM, so its digest is taken first.
  if [ -f "$sbom" ] && ! sbom_digest=$(file_digest "$sbom"); then
    echo "FAIL: $name: the SBOM's digest cannot be computed"
    status=1
  fi
  # The image starts with no network and no mount, so its own code reaches nothing while it answers.
  local probe=(docker run --rm --pull never)
  [ -z "$platform" ] || probe+=(--platform "$platform")
  for path in "${writable[@]}"; do
    if ! "${probe[@]}" --network none --entrypoint test "$ref" -d "$path" -a -w "$path"; then
      echo "FAIL: $name: the image's user cannot write $path, the image holds no test command to ask, or this runner cannot start a ${platform:-native} image"
      status=1
    fi
  done
  if [ -n "${EXTRA_CHECK:-}" ]; then
    if [[ ! $EXTRA_CHECK =~ ^[A-Za-z0-9._/-]+$ || $EXTRA_CHECK == /* || $EXTRA_CHECK == *..* ]]; then
      echo "FAIL: $name: the extra check $EXTRA_CHECK is no path inside the repository"
      status=1
    elif ! (cd "$repo" && bash "./$EXTRA_CHECK" "$ref"); then
      echo "FAIL: $name: the extra check $EXTRA_CHECK refused the image"
      status=1
    fi
  fi
  now=$(image_id "$ref")
  if [ "$now" != "$scanned" ]; then
    echo "FAIL: $name: $ref names ${now:-no image} after the extra check, and the gates scanned $scanned"
    status=1
  fi
  if [ "$status" -eq 0 ] && [ "$push" = true ] \
    && ! { docker save -o "$out/$name.tar" "$ref" && image_digest=$(file_digest "$out/$name.tar"); }; then
    echo "FAIL: $name: the image could not be saved with its digest"
    image_digest=""
    status=1
  fi
  # The extra check could have left a file here that cannot be written over.
  rm -f "$record"
  if jq -cn --arg n "$name" --arg image "$image_digest" --arg sbom "$sbom_digest" \
    '{($n): ({$image, $sbom} | map_values(select(. != "")))}' > "$record"; then
    echo "$name: the digests of the files stored for the later jobs are $(< "$record")"
  else
    echo "FAIL: $name: the digests of the stored files could not be recorded"
    status=1
  fi
  if [ "$status" -eq 0 ]; then
    echo "ok: $name passed every image gate"
  else
    rm -f "$out/$name.tar"
    echo "FAIL: $name failed the image gates"
  fi
  exit "$status"
}

main "$@"
