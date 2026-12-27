#!/usr/bin/env bash
# template-lib.sh holds what every gate script of the Go CI template shares: the kit's own root, the pinned
# tools it lists in security/tools.pin, securitygate, which judges each report, and the comparison of a stored
# file with the digest the image job reported for it.
#
# Usage: source this file from a script in the kit's scripts/ directory or a workflow step at the kit's root, then
#   bin=$(template_tool <name>)
#   securitygate judge -tool <scanner> -report <file> -out <findings.json> ...
#   compare_stored <stored-digests output> <image|sbom> <folder> <suffix>
# It runs on Linux alone, since securitygate runs from /proc.
#
# Why this exists. Each gate reads its config and pins from the kit it runs from, never from the scanned
# repository, and judges its report by the one stop rule securitygate holds. A later job proves an image
# tarball or SBOM is the one the image job stored by one comparison.

TEMPLATE_KIT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
readonly TEMPLATE_KIT

# shellcheck source=scripts/pinned-tool.sh
. "$TEMPLATE_KIT/scripts/pinned-tool.sh"

template_tool() {
  pinned_tool_from "$TEMPLATE_KIT/security/tools.pin" "$1"
}

# securitygate builds the judge once per script run, since its source is the kit's and no released binary exists,
# and again in each subshell that calls it before the script itself has.
securitygate() {
  [ -n "${TEMPLATE_SECURITYGATE:-}" ] || build_securitygate || return 2
  "$TEMPLATE_SECURITYGATE" "$@"
}

# build_securitygate keeps the program open and deletes its folder at once, since an EXIT trap doing so later
# would replace the caller's own or be replaced by it.
build_securitygate() {
  local folder program status=0
  folder=$(mktemp -d) || return 1
  # A caller's workspace leaves the kit out, and go would refuse to build it there.
  if GOWORK=off go -C "$TEMPLATE_KIT" build -o "$folder/securitygate" ./security/securitygate && exec {program}< "$folder/securitygate"; then
    TEMPLATE_SECURITYGATE=/proc/self/fd/$program
  else
    echo "ERROR: securitygate could not be built from $TEMPLATE_KIT" >&2
    status=1
  fi
  rm -rf "$folder"
  return "$status"
}

# A scanner that wrote no report did not run to the end, so it is never read as clean.
judge_scan() {
  local tool="$1" report="$2" out="$3" repo="$4" expect="${5:--1}" exit="${6:-0}"
  if [ ! -s "$report" ]; then
    echo "ERROR: $tool wrote no report (exit $exit), so it did not run to the end"
    return 2
  fi
  # Every scanner runs with its findings kept out of its exit status, save osv-scanner, whose 1 means it found some.
  if [ "$exit" -ne 0 ] && ! { [ "$tool" = osv-scanner ] && [ "$exit" -eq 1 ]; }; then
    echo "ERROR: $tool exited $exit, so its report cannot be read as complete"
    return 2
  fi
  local strict=()
  [ "${REFUSE_FIXABLE_EXCEPTIONS:-false}" != true ] || strict=(-refuse-fixable-exceptions)
  securitygate judge -tool "$tool" -report "$report" -out "$out/$tool.findings.json" \
    -exceptions "$repo/security/exceptions.yaml" -expect-files "$expect" "${strict[@]}" "${@:7}" 2>&1
}

# base_commit prints the start of SCAN_RANGE when the clone holds that commit, so a gate can judge each finding
# against the same scan of the base; it prints nothing for a run that names no range, saying so on stderr.
base_commit() {
  local repo="$1" given="${SCAN_RANGE:-}"
  if [[ "$given" != *..* ]]; then
    echo "no base commit is named for this run, so every finding is judged as new" >&2
    return 0
  fi
  git -C "$repo" rev-parse --verify -q "${given%%..*}^{commit}" 2>/dev/null || {
    echo "the clone does not hold the base commit ${given%%..*}, so every finding is judged as new" >&2
    return 0
  }
}

# judge_base judges a scan of the base commit with no exception into <findings file>, the baseline a head scan
# is judged against, and fails when that scan cannot be read, so the head is judged as new.
judge_base() {
  local tool="$1" report="$2" findings="$3" status=0 said="Trivy wrote no report"
  rm -f "$findings"
  if [ -s "$report" ]; then
    # A command substitution would build securitygate in a subshell, and the head's judgement would build it again.
    securitygate judge -tool "$tool" -report "$report" -out "$findings" > "$findings.log" 2>&1 || status=$?
    said=$(< "$findings.log")
  fi
  # The judge exits 1 on the base's own findings; any other failure leaves its findings file unproven.
  if [ "$status" -gt 1 ] || [ ! -s "$findings" ]; then
    printf '%s\n' "$said" | tail -n 20
    echo "the base commit's $tool scan could not be read (exit $status), so every finding is judged as new"
    return 1
  fi
}

# commit_files writes every file of the commit at <ref>, by default the checked-out one, to <folder>/tree, where
# git archive would leave out a file an export-ignore attribute names.
commit_files() {
  # This job holds no credential to download a Git LFS file, so it stays the pointer the commit holds.
  GIT_INDEX_FILE="$2/index" git -C "$1" read-tree "${3:-HEAD}" \
    && GIT_LFS_SKIP_SMUDGE=1 GIT_INDEX_FILE="$2/index" git -C "$1" checkout-index --all --prefix="$2/tree/"
}

# go_modules prints every module path a go.mod file of the commit at <ref> declares, the code a repository
# builds itself, and fails on a go.mod whose module line it cannot read, so no module goes unlisted.
go_modules() {
  local paths=() path content module
  # git quotes an unusual path unless -z, which would hide its go.mod.
  mapfile -d '' paths < <(git -C "$1" ls-tree -r -z --name-only "$2") && wait "$!" || return 1
  for path in "${paths[@]}"; do
    case "$path" in
      go.mod | */go.mod)
        content=$(git -C "$1" show "$2:$path") || return 1
        # Go reads a carriage return as a space, so a go.mod with Windows line endings declares the same module.
        content=${content//$'\r'/}
        # A module path may be quoted, a raw string or the one line of a module ( ) block.
        module=$(awk '
          $1 ~ /^\/\// { next }
          block && $1 == ")" { exit }
          block && NF { print $1; exit }
          ($1 == "module" && $2 == "(") || $1 == "module(" { block = 1; next }
          $1 == "module" { print $2; exit }
        ' <<<"$content" | tr -d '"`')
        case "$module" in
          "" | *[\(\)]* | *[[:space:][:cntrl:]]*)
            echo "$path at $2 declares no module this script can read" >&2
            return 1
            ;;
        esac
        printf '%s\n' "$module"
        ;;
    esac
  done
}

# file_digest prints a file's sha256 as sha256:<hex>, and fails when the file cannot be read.
file_digest() {
  local sum
  sum=$(sha256sum < "$1") || return 1
  sum=${sum%% *}
  [[ $sum =~ ^[0-9a-f]{64}$ ]] && printf 'sha256:%s' "$sum"
}

# compare_stored fails on any difference between the files under <folder> ending in <suffix> and the digests the
# image job reported, naming each and deleting a refused file so no later step stores or pushes it.
compare_stored() {
  local reported="$1" key="$2" folder="${3%/}" suffix="$4" lines name path file digest expected status=0 files=()
  local -A want=() found=()
  [ -n "$reported" ] || reported='{}'
  if ! lines=$(jq -r --arg key "$key" 'to_entries[] | select(.value[$key]) | "\(.key) \(.value[$key])"' <<<"$reported"); then
    echo "FAIL: the digests the image job reported cannot be read, so every stored $key is refused"
    lines=""
    status=1
  fi
  while read -r name digest; do
    [ -z "$name" ] || want[$name$suffix]=$digest
  done <<<"$lines"
  if [ -d "$folder" ] && ! { mapfile -d '' files < <(find "$folder" ! -type d -name "*$suffix" -print0) && wait "$!"; }; then
    echo "FAIL: the files stored in $folder cannot be listed"
    status=1
  fi
  for file in "${files[@]}"; do
    path=${file#"$folder"/}
    found[$path]=1
    expected=${want[$path]:-none}
    digest=$(file_digest "$file") || digest=unreadable
    if [ "$digest" = "$expected" ]; then
      echo "ok: ${path%"$suffix"}: the stored $key is $digest, as the image job reported"
    else
      echo "FAIL: ${path%"$suffix"}: the stored $key is $digest and the image job reported $expected, so it is refused"
      rm -f "$file"
      status=1
    fi
  done
  for path in "${!want[@]}"; do
    [ -z "${found[$path]:-}" ] || continue
    echo "FAIL: ${path%"$suffix"}: no $key is stored, and the image job reported ${want[$path]}"
    status=1
  done
  return "$status"
}

# known_login refuses a login method the template does not list, since each listed one uses a short-lived
# credential and any other would mean a stored secret.
known_login() {
  case "$1" in
    github-packages | ecr) return 0 ;;
  esac
  echo "ERROR: the login method $1 is not one the template lists: github-packages, ecr" >&2
  return 2
}

# registry_login logs crane in to the registry's host, which cosign then reads too.
registry_login() {
  local crane="$1" host="${2%%/*}" login="$3" status=0
  known_login "$login" || return 2
  case "$login" in
    github-packages) printf '%s' "${REGISTRY_TOKEN:-}" | "$crane" auth login "$host" -u "${GITHUB_ACTOR:-}" --password-stdin || status=1 ;;
    ecr) aws ecr get-login-password --region "${AWS_REGION:-}" | "$crane" auth login "$host" -u AWS --password-stdin || status=1 ;;
  esac
  [ "$status" -eq 0 ] || echo "FAIL: logging in to $host by $login failed"
  return "$status"
}

# tag_digest prints the digest <ref> names, or nothing where the registry holds no such tag or repository, and
# fails printing the registry's answer where that cannot be read.
tag_digest() {
  local crane="$1" ref="$2" err status=0
  err=$(mktemp) || return 1
  # Registries word a missing tag or repository differently, and Harbor's NOT_FOUND is no code of the OCI specification.
  if ! "$crane" digest "$ref" 2>"$err" && ! grep -qE 'MANIFEST_UNKNOWN|NAME_UNKNOWN|NOT_FOUND|status code 404\b' "$err"; then
    cat "$err"
    status=1
  fi
  rm -f "$err"
  return "$status"
}

# tag_unmoved passes where <ref> names no image yet or <digest> already, since ghcr.io lets a push move a tag that
# an ECR repository with immutable tags keeps.
tag_unmoved() {
  local crane="$1" ref="$2" digest="$3" held
  if ! held=$(tag_digest "$crane" "$ref"); then
    echo "FAIL: whether $ref exists cannot be read: $held"
    return 1
  fi
  if [ -n "$held" ] && [ "$held" != "$digest" ]; then
    echo "FAIL: $ref already names $held, not $digest; moving it is refused"
    return 1
  fi
}

# refused_to_anonymous reads a package's tags (ls) before a push, or the pushed image (manifest), with no credential.
refused_to_anonymous() {
  local crane="$1" verb="$2" ref="$3" anon answer refusal='UNAUTHORIZED|DENIED|status code (401|403)\b'
  # Only before the push can the package be missing.
  [ "$verb" != ls ] || refusal+='|NAME_UNKNOWN|status code 404\b'
  anon=$(mktemp -d) || return 1
  if answer=$(DOCKER_CONFIG="$anon" "$crane" "$verb" "$ref" 2>&1 >/dev/null); then
    rm -rf "$anon"
    echo "FAIL: $ref reads as public to an anonymous reader, and the caller asks that it does not"
    return 1
  fi
  rm -rf "$anon"
  # A network error names the address it could not reach, and a package may be called app-404.
  if grep -qE "$refusal" <<<"$answer"; then
    echo "ok: $ref is refused to an anonymous reader"
    return 0
  fi
  echo "FAIL: whether $ref reads as public cannot be read: $answer"
  return 1
}

# A keyless signature from a GitHub Actions run carries a certificate this issuer granted.
readonly SIGNER_ISSUER=https://token.actions.githubusercontent.com

# signed_as <cosign> <identity> <ref> [flag ...] hands cosign each further flag, such as one naming the caller's repository.
signed_as() {
  local cosign="$1" identity="$2" ref="$3"
  shift 3
  "$cosign" verify --certificate-identity "$identity" --certificate-oidc-issuer "$SIGNER_ISSUER" "$@" "$ref" >/dev/null
}

tracked_count() {
  local files
  # Without -z git quotes a name holding a special character, so a pattern ending in $ would miss that file.
  files=$(set -o pipefail; git -C "$1" ls-files -z 2>/dev/null | tr '\0' '\n') || return 2
  [ -z "${3:-}" ] || files=$(grep -Ev "$3" <<<"$files")
  grep -Ec "$2" <<<"$files" || true
}
