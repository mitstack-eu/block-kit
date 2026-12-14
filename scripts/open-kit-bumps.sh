#!/usr/bin/env bash
# open-kit-bumps.sh — after a kit release, open a pull request taking the
# release in every repository whose go.mod requires an older one, and arm
# auto-merge on it.
#
# Explained in docs/maintainers.md, "Release".
#
# Usage:
#   scripts/open-kit-bumps.sh --module <module path> --version <vX.Y.Z>
#                             [--sibling <module path>]...
#   scripts/open-kit-bumps.sh --token-repositories
#
#   --module <path>   the released module, as go.mod names it.
#   --version <tag>   its release tag.
#   --sibling <path>  a nested module the same release tags at the same
#                     version, raised alongside wherever a bumped repository
#                     requires it. Repeat for each.
#   --token-repositories  print the repository names MITSTACK_KIT_BUMP_REPOSITORIES
#                     lists, comma-joined, for the token's repositories input,
#                     and refuse a list naming none or holding anything but
#                     bare repository names, which never start with a hyphen
#                     and are never . or ..
#
# GH_TOKEN holds an installation token of the GitHub App that
# open-kit-bumps.yml mints, and the repositories that installation reaches are
# the candidates.
# git commits with the GIT_AUTHOR_* and GIT_COMMITTER_* identity the caller
# exports.
#
# Only a candidate's root go.mod is read. A repository whose default branch
# requires no status check is named as refused, since auto-merge there would
# merge an unchecked change, and so is one whose auto-merge is off, since its
# bump would wait for a person. An archived candidate is named as skipped.
#
#   exit 0  every candidate was bumped, is up to date, or was named as refused
#           or skipped
#   exit 1  a candidate could not be read or bumped, each named on stderr
#   exit 2  a bad argument, or a refused list of repositories
#
# It exists because a kit fix reaches a block only when the block requires
# the new release, and a person opening each of those pull requests by hand
# is the step that kept fixes from reaching blocks.
set -uo pipefail

readonly MODULE_SHAPE='^[a-z0-9.-]+\.[a-z]+(/[A-Za-z0-9._~-]+)+$'
readonly VERSION_SHAPE='^v[0-9]+\.[0-9]+\.[0-9]+$'
readonly REPO_SHAPE='^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$'
readonly REPO_NAME_SHAPE='^[A-Za-z0-9._][A-Za-z0-9._-]*$'
readonly BRANCH_SHAPE='^[A-Za-z0-9._/-]+$'
readonly BUMP_PREFIX=kit-bump
readonly RELEASE_CLASS=correctness-fix
# gh lists 30 pull requests unless told otherwise, and a busy repository holds more open ones.
readonly PR_LIST_LIMIT=1000

MODULE=""
VERSION=""
SIBLINGS=()
opened=0
refused=0
skipped=0
current=0
failed=0

usage_error() {
  echo "open-kit-bumps: $*" >&2
  exit 2
}

parse_args() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --module) MODULE=${2:-}; shift 2 || usage_error "--module needs a value" ;;
      --version) VERSION=${2:-}; shift 2 || usage_error "--version needs a value" ;;
      --sibling) SIBLINGS+=("${2:-}"); shift 2 || usage_error "--sibling needs a value" ;;
      *) usage_error "unknown argument $1" ;;
    esac
  done
  [ -n "$MODULE" ] || usage_error "--module is required"
  [[ "$MODULE" =~ $MODULE_SHAPE ]] || usage_error "--module $MODULE is not a module path"
  [[ "$VERSION" =~ $VERSION_SHAPE ]] || usage_error "--version $VERSION is not a release tag such as v1.2.3"
  local sibling
  for sibling in "${SIBLINGS[@]}"; do
    [[ "$sibling" =~ $MODULE_SHAPE ]] || usage_error "--sibling $sibling is not a module path"
  done
  [ -n "${GH_TOKEN:-}" ] || usage_error "GH_TOKEN must hold the App's installation token"
}

# bare_repository_name <name> succeeds for a repository name with no owner, which never starts with a hyphen and is never . or ..
bare_repository_name() {
  [[ "$1" =~ $REPO_NAME_SHAPE && "$1" != . && "$1" != .. ]]
}

# The token action mints for every repository of the installation when it gets no names, so a list naming none is refused.
token_repositories() {
  local names=() name joined=""
  IFS=$', \t\r\n' read -r -d '' -a names <<<"${MITSTACK_KIT_BUMP_REPOSITORIES:-}"
  for name in "${names[@]}"; do
    [ -n "$name" ] || continue
    bare_repository_name "$name" || usage_error "MITSTACK_KIT_BUMP_REPOSITORIES: '$name' is not a bare repository name, such as first-block"
    joined+="${joined:+,}$name"
  done
  [ -n "$joined" ] || usage_error "MITSTACK_KIT_BUMP_REPOSITORIES names no repository, so no token is minted. Set it to the comma-separated names of the repositories this kit bumps."
  printf '%s\n' "$joined"
}

kit_repository() { local rest=${MODULE#*/}; echo "${rest%%/*}/$(cut -d/ -f2 <<<"$rest")"; }
kit_label() { echo "${MODULE#*/*/}"; }
bump_branch() { echo "$BUMP_PREFIX/$(kit_label | tr / -)-$VERSION"; }

lower_of() { printf '%s\n%s\n' "$1" "$2" | sort -V | head -n1; }

# version_below <a> <b> succeeds when version a precedes version b, a pre-release or pseudo-version preceding the release of its own base.
version_below() {
  local a=${1#v} b=${2#v} a_base b_base a_pre="" b_pre=""
  a=${a%%+*} b=${b%%+*}
  [ "$a" != "$b" ] || return 1
  a_base=${a%%-*} b_base=${b%%-*}
  [ "$a_base" = "$a" ] || a_pre=${a#*-}
  [ "$b_base" = "$b" ] || b_pre=${b#*-}
  if [ "$a_base" != "$b_base" ]; then
    [ "$(lower_of "$a_base" "$b_base")" = "$a_base" ]
    return
  fi
  [ -n "$a_pre" ] || return 1
  [ -n "$b_pre" ] || return 0
  [ "$(lower_of "$a_pre" "$b_pre")" = "$a_pre" ]
}

# required_version <module> <go.mod> prints the version go.mod's require directives name for module, or nothing.
required_version() {
  local dir status
  dir=$(mktemp -d)
  printf '%s\n' "$2" >"$dir/go.mod"
  go mod edit -json "$dir/go.mod" | jq -r --arg m "$1" '(.Require // [])[] | select(.Path == $m) | .Version'
  status=$?
  rm -rf "$dir"
  return $status
}

# list_candidates prints each repository the installation reaches as its name, default branch and whether it is archived.
list_candidates() {
  gh api --paginate /installation/repositories \
    --jq '.repositories[] | "\(.full_name) \(.default_branch) \(.archived == true)"'
}

# read_go_mod <repo> <branch> prints go.mod, prints nothing when the repository has none, and fails on any other error.
read_go_mod() {
  local body err
  err=$(mktemp)
  if body=$(gh api "repos/$1/contents/go.mod?ref=$2" --jq .content 2>"$err"); then
    rm -f "$err"
    base64 -d <<<"$body"
    return
  fi
  if grep -qF '(HTTP 404)' "$err"; then
    rm -f "$err"
    return 0
  fi
  cat "$err" >&2
  rm -f "$err"
  return 1
}

# required_check_count <repo> <branch> counts the status checks branch protection and rulesets require on branch.
required_check_count() {
  local protected ruled
  # shellcheck disable=SC2016 # $c is a jq variable.
  protected=$(gh api "repos/$1/branches/$2" --jq '
    if .protection == null then error("the branch read carries no protection") else . end
    | (.protection.required_status_checks // {}) as $c
    | if ($c.enforcement_level // "off") == "off" then 0
      else [($c.contexts // [])[], ($c.checks // [])[].context] | unique | length end') || return 1
  ruled=$(gh api "repos/$1/rules/branches/$2" --jq '
    [.[] | select(.type == "required_status_checks") | .parameters.required_status_checks[]] | length') || return 1
  echo $((protected + ruled))
}

# refusal <repo> <branch> prints why a bump may not open in repo, or nothing when it may, and fails when the settings cannot be read.
refusal() {
  local checks auto_merge
  checks=$(required_check_count "$1" "$2") || return 1
  [[ "$checks" =~ ^[0-9]+$ ]] || return 1
  if [ "$checks" -eq 0 ]; then
    echo "its $2 branch requires no status check, so auto-merge would merge an unchecked change"
    return
  fi
  auto_merge=$(gh api "repos/$1" --jq '.allow_auto_merge') || return 1
  case "$auto_merge" in
    true) ;;
    false) echo "auto-merge is switched off, so a bump would wait for a person" ;;
    *) return 1 ;;
  esac
}

# The awk prelude shared by the manifest reads and the rewrite: in_spec is set inside spec:, and a key is spec's own when it sits at spec's first child indent.
# shellcheck disable=SC2016 # $0 and $1 are awk fields.
readonly SPEC_AWK='
  function indent_of(line) { match(line, /[^ ]/); return RSTART - 1 }
  /^spec:/ { in_spec = 1; child = -1 }
  in_spec && /^[^ ]/ && !/^spec:/ { in_spec = 0 }
  in_spec && !/^spec:/ && /[^ ]/ && child < 0 { child = indent_of($0) }
  function own(key) { return in_spec && indent_of($0) == child && $1 == key }
'

# spec_value <file> <key> prints the value of spec's own key, unquoted, or nothing.
spec_value() {
  awk -v key="$2:" "$SPEC_AWK"' own(key) { v = $2; gsub(/["'\'']/, "", v); print v; exit }' "$1"
}

# raise_manifest <file> raises spec.version's patch level, names the release a correctness fix and rewrites its note, printing the new version.
raise_manifest() {
  local file=$1 old new major minor patch note has_class has_note
  old=$(spec_value "$file" version)
  [[ "$old" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "manifest.yaml's spec.version '$old' is not MAJOR.MINOR.PATCH" >&2; return 1; }
  IFS=. read -r major minor patch <<<"$old"
  new="$major.$minor.$((patch + 1))"
  note="$new: the block builds on $(kit_label) $VERSION, and its own code is unchanged."
  has_class=$(spec_value "$file" releaseClass)
  has_note=$(spec_value "$file" releaseNote)
  awk -v new="$new" -v class="$RELEASE_CLASS" -v note="$note" -v has_class="$has_class" -v has_note="$has_note" "$SPEC_AWK"'
    function pad(n,   s) { s = ""; while (n-- > 0) s = s " "; return s }
    /^spec:/ { print; next }
    skipping && ($0 ~ /^[ ]*$/ || indent_of($0) > key_indent) { next }
    { skipping = 0 }
    own("version:") {
      key_indent = indent_of($0)
      print pad(key_indent) "version: " new
      if (!has_class) print pad(key_indent) "releaseClass: " class
      if (!has_note) { print pad(key_indent) "releaseNote: >-"; print pad(key_indent + 2) note }
      next
    }
    own("releaseClass:") { print pad(indent_of($0)) "releaseClass: " class; next }
    own("releaseNote:") {
      key_indent = indent_of($0)
      print pad(key_indent) "releaseNote: >-"
      print pad(key_indent + 2) note
      skipping = 1
      next
    }
    { print }
  ' "$file" >"$file.new" && mv "$file.new" "$file" || return 1
  echo "$new"
}

# raise_workflow_refs <dir> <old> moves each call into the kit's repository at old, and its kit-ref, to the new release.
raise_workflow_refs() {
  local dir=$1 old=${2//./\\.} repo workflow
  repo=$(kit_repository)
  for workflow in "$dir"/.github/workflows/*.yml "$dir"/.github/workflows/*.yaml; do
    [ -f "$workflow" ] || continue
    grep -qF "$repo/.github/workflows/" "$workflow" || continue
    sed -i -E \
      -e "s#(uses:[[:space:]]*${repo}/\.github/workflows/[^@[:space:]]+)@${old}([[:space:]]|\$)#\1@${VERSION}\2#" \
      -e "s#^([[:space:]]*kit-ref:[[:space:]]*[\"']?)${old}([\"']?[[:space:]]*(\#.*)?)\$#\1${VERSION}\2#" \
      "$workflow" || return 1
  done
}

# modules_to_raise <go.mod> prints module@version for the released module and each sibling go.mod requires.
modules_to_raise() {
  local go_mod=$1 sibling required
  echo "$MODULE@$VERSION"
  for sibling in "${SIBLINGS[@]}"; do
    required=$(required_version "$sibling" "$go_mod") || return 1
    [ -z "$required" ] || echo "$sibling@$VERSION"
  done
}

# open_bump <repo> <base> <old> <go.mod> clones repo, commits the bump on its branch, pushes it, and opens the pull request, printing its url.
open_bump() {
  local repo=$1 base=$2 old=$3 go_mod=$4 dir branch title new url raise
  local -a targets
  raise=$(modules_to_raise "$go_mod") || return 1
  mapfile -t targets <<<"$raise"
  branch=$(bump_branch)
  dir=$(mktemp -d)
  title="${repo#*/} takes $(kit_label) $VERSION"
  {
    git clone -q --depth 1 --branch "$base" "https://github.com/$repo" "$dir/repo" &&
      cd "$dir/repo" &&
      git checkout -q -b "$branch" &&
      go get "${targets[@]}" &&
      go mod tidy &&
      raise_workflow_refs . "$old" &&
      { [ ! -f manifest.yaml ] || { new=$(raise_manifest manifest.yaml) && title="${repo#*/} $new takes $(kit_label) $VERSION"; }; } &&
      git add -A &&
      git commit -q -m "$title" &&
      git push -q --force origin "HEAD:refs/heads/$branch" &&
      url=$(gh pr create --repo "$repo" --base "$base" --head "$branch" --title "$title" \
        --body "$(kit_label) released $VERSION. This raises the requirement in go.mod, and moves any call into the kit's workflows to the same release. In a block it also raises the patch version and rewrites the release note. Auto-merge merges it once every check this repository requires passes; a red check keeps it open. The kit's release job opened it." ) &&
      echo "$url"
  }
  local status=$?
  cd / && rm -rf "$dir"
  return $status
}

# close_older_bumps <repo> <url> closes each open bump of this module for an older release, naming the one replacing it.
close_older_bumps() {
  local repo=$1 url=$2 prefix bumps number head release
  prefix="$BUMP_PREFIX/$(kit_label | tr / -)-"
  bumps=$(gh pr list --repo "$repo" --state open --limit "$PR_LIST_LIMIT" --json number,headRefName \
    --jq ".[] | select(.headRefName | startswith(\"$prefix\")) | \"\(.number) \(.headRefName)\"") || return 1
  while read -r number head; do
    [ -n "$number" ] || continue
    release=${head#"$prefix"}
    # A nested module's bump branch shares the prefix, so only a remainder that is a release tag names a bump of this module.
    [[ "$release" =~ $VERSION_SHAPE ]] || continue
    version_below "$release" "$VERSION" || continue
    gh pr close "$number" --repo "$repo" --delete-branch \
      --comment "Replaced by $url, which takes $(kit_label) $VERSION." || return 1
  done <<<"$bumps"
}

# open_bump_url <repo> prints the url of an open bump to this release, left by an earlier run of the same release.
open_bump_url() {
  gh pr list --repo "$1" --state open --head "$(bump_branch)" --json headRefName,url \
    --jq ".[] | select(.headRefName == \"$(bump_branch)\") | .url"
}

# finish_bump <repo> <url> arms auto-merge on the bump and closes older ones, which a rerun repeats when an earlier run stopped between them.
finish_bump() {
  gh pr merge "$2" --auto --squash >&2 || { fail_repo "$1" "auto-merge could not be armed on $2"; return; }
  close_older_bumps "$1" "$2" || fail_repo "$1" "an older bump could not be closed"
}

fail_repo() {
  echo "failed: $1: $2" >&2
  failed=$((failed + 1))
}

# bump_repository <repo> <base> judges one candidate and opens its bump when one is owed.
bump_repository() {
  local repo=$1 base=$2 go_mod old why url
  [[ "$repo" =~ $REPO_SHAPE && "$base" =~ $BRANCH_SHAPE ]] || { fail_repo "$repo" "the installation listed it with an unexpected name or branch"; return; }
  go_mod=$(read_go_mod "$repo" "$base") || { fail_repo "$repo" "its go.mod could not be read"; return; }
  [ -n "$go_mod" ] || return 0
  old=$(required_version "$MODULE" "$go_mod") || { fail_repo "$repo" "its go.mod could not be parsed"; return; }
  [ -n "$old" ] || return 0
  if ! version_below "$old" "$VERSION"; then
    echo "up to date: $repo requires $MODULE $old"
    current=$((current + 1))
    return
  fi
  why=$(refusal "$repo" "$base") || { fail_repo "$repo" "its required checks or auto-merge setting could not be read"; return; }
  if [ -n "$why" ]; then
    echo "refused: $repo: $why"
    refused=$((refused + 1))
    return
  fi
  url=$(open_bump_url "$repo") || { fail_repo "$repo" "its open pull requests could not be listed"; return; }
  if [ -n "$url" ]; then
    echo "already open: $url"
    current=$((current + 1))
  else
    url=$(open_bump "$repo" "$base" "$old" "$go_mod") || { fail_repo "$repo" "the bump from $old to $VERSION could not be opened"; return; }
    echo "opened $url"
    opened=$((opened + 1))
  fi
  finish_bump "$repo" "$url"
}

main() {
  if [ "${1:-}" = --token-repositories ]; then
    [ "$#" -eq 1 ] || usage_error "--token-repositories takes no other argument"
    token_repositories
    return
  fi
  parse_args "$@"
  local candidates repo base archived
  candidates=$(list_candidates) || { echo "open-kit-bumps: the installation's repositories could not be listed" >&2; exit 1; }
  [ -n "${candidates//[[:space:]]/}" ] || { echo "open-kit-bumps: the installation reaches no repository" >&2; exit 1; }
  while read -r repo base archived; do
    [ -n "$repo" ] || continue
    if [ "$archived" = true ]; then
      echo "skipped (archived): $repo"
      skipped=$((skipped + 1))
      continue
    fi
    # git, go and gh run inside, and none of them may read the candidate list.
    bump_repository "$repo" "$base" </dev/null
  done <<<"$candidates"
  echo "open-kit-bumps: $(kit_label) $VERSION: $opened opened, $current up to date, $refused refused, $skipped skipped, $failed failed"
  [ "$failed" -eq 0 ]
}

main "$@"
