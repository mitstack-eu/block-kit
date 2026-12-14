#!/usr/bin/env bash
# A kit release opens a bump in each checked repository requiring an older release, and names every other one as refused, up to date or failed.
set -uo pipefail

# A runner redirects git's object and config storage, so every scratch repository is isolated from the ambient environment.
# shellcheck source=scripts/testlib-hermetic-git.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/testlib-hermetic-git.sh"
hermetic_git_env

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SCRIPT="$HERE/open-kit-bumps.sh"

ROOT="$(mktemp -d)"
# A module cache made without -modcacherw is read-only, which rm cannot delete.
cleanup() { chmod -R u+w "$ROOT" 2>/dev/null; rm -rf "$ROOT"; }
trap cleanup EXIT

ORG="$ROOT/org"   # one bare remote per repository, where the rewritten github URL points
API="$ROOT/api"   # the fake gh's answers, one folder per repository
BIN="$ROOT/bin"
LOG="$ROOT/gh.log"
WORK="$ROOT/work"
mkdir -p "$ORG" "$API" "$BIN" "$WORK"
: >"$LOG"

# Every clone, push and go module fetch of github.com/mitstack-eu reaches the bare remotes instead.
export GIT_CONFIG_COUNT=1
export GIT_CONFIG_KEY_0="url.file://$ORG/.insteadOf"
export GIT_CONFIG_VALUE_0="https://github.com/mitstack-eu/"
export GIT_ALLOW_PROTOCOL=file:https
export GOPROXY=direct GOSUMDB=off GOTOOLCHAIN=local GOWORK=off GOFLAGS=-modcacherw
export GOMODCACHE="$ROOT/modcache"
export FAKE_GH_LOG="$LOG" FAKE_GH_API="$API" FAKE_GH_ORG="$ORG"
export PATH="$BIN:$PATH"
export GH_TOKEN=fake-installation-token

# shellcheck source=scripts/testlib-assert.sh
. "$HERE/testlib-assert.sh"

# log_has_line <needle>... succeeds when one gh call holds every needle.
log_has_line() {
  local line needle
  while IFS= read -r line; do
    for needle in "$@"; do
      [[ "$line" == *"$needle"* ]] || continue 2
    done
    return 0
  done <"$LOG"
  return 1
}

assert_gh_called() { # assert_gh_called <desc> <needle>...
  local desc=$1; shift
  if log_has_line "$@"; then ok; else
    bad "$desc: no gh call holds $*"
    indent <"$LOG"
  fi
}

assert_gh_not_called() { # assert_gh_not_called <desc> <needle>...
  local desc=$1; shift
  if log_has_line "$@"; then
    bad "$desc: a gh call holds $*"
    indent <"$LOG"
  else ok; fi
}

# branch_file <repo> <branch> <path> prints the file as the pushed branch holds it.
branch_file() {
  git --git-dir="$ORG/$1" show "$2:$3" 2>/dev/null
}

assert_branch_file_has() { # assert_branch_file_has <desc> <repo> <branch> <path> <exact line>
  local body
  body="$(branch_file "$2" "$3" "$4")"
  if grep -qxF -- "$5" <<<"$body"; then ok; else
    bad "$1: $2 $3:$4 lacks the line '$5'"
    indent <<<"$body"
  fi
}

assert_branch_file_contains() { # assert_branch_file_contains <desc> <repo> <branch> <path> <needle>
  local body
  body="$(branch_file "$2" "$3" "$4")"
  if grep -qF -- "$5" <<<"$body"; then ok; else
    bad "$1: $2 $3:$4 does not contain '$5'"
    indent <<<"$body"
  fi
}

assert_branch_file_lacks() { # assert_branch_file_lacks <desc> <repo> <branch> <path> <needle>
  local body
  body="$(branch_file "$2" "$3" "$4")"
  if grep -qF -- "$5" <<<"$body"; then
    bad "$1: $2 $3:$4 still contains '$5'"
    indent <<<"$body"
  else ok; fi
}

assert_no_bump_branch() { # assert_no_bump_branch <desc> <repo>
  local branches
  branches="$(git --git-dir="$ORG/$2" for-each-ref --format='%(refname:short)' refs/heads/kit-bump)"
  if [ -z "$branches" ]; then ok; else
    bad "$1: $2 holds bump branches: $branches"
  fi
}

# The fake gh logs each call and answers from $FAKE_GH_API, reading go.mod from the bare remote as the contents API would.
cat >"$BIN/gh" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >>"$FAKE_GH_LOG"
filter="" repo="" args=()
while [ $# -gt 0 ]; do
  case "$1" in
    --jq) filter=$2; shift 2 ;;
    -R|--repo) repo=$2; shift 2 ;;
    --paginate) shift ;;
    -H) shift 2 ;;
    *) args+=("$1"); shift ;;
  esac
done
answer() { if [ -n "$filter" ]; then jq -r "$filter"; else cat; fi; }
missing() { echo "gh: Not Found (HTTP 404)" >&2; exit 1; }
api() {
  local path=${1#/} name
  case "$path" in
    installation/repositories) cat "$FAKE_GH_API/installation.json" ;;
    repos/mitstack-eu/*/contents/go.mod\?ref=*)
      name=${path#repos/mitstack-eu/}; name=${name%%/*}
      git --git-dir="$FAKE_GH_ORG/$name" show "${path##*ref=}:go.mod" >/dev/null 2>&1 || missing
      jq -n --arg c "$(git --git-dir="$FAKE_GH_ORG/$name" show "${path##*ref=}:go.mod" | base64 -w0)" '{content: $c, encoding: "base64"}' ;;
    repos/mitstack-eu/*/rules/branches/*)
      name=${path#repos/mitstack-eu/}; name=${name%%/*}
      if [ -f "$FAKE_GH_API/$name/rules.json" ]; then cat "$FAKE_GH_API/$name/rules.json"; else echo '[]'; fi ;;
    repos/mitstack-eu/*/branches/*)
      name=${path#repos/mitstack-eu/}; name=${name%%/*}
      cat "$FAKE_GH_API/$name/branch.json" ;;
    repos/mitstack-eu/*)
      name=${path#repos/mitstack-eu/}
      [ -f "$FAKE_GH_API/$name/repo.json" ] || missing
      cat "$FAKE_GH_API/$name/repo.json" ;;
    *) echo "fake gh: no answer for api $path" >&2; exit 3 ;;
  esac
}
case "${args[0]}" in
  api) api "${args[1]}" | answer ;;
  pr)
    case "${args[1]}" in
      list) cat "$FAKE_GH_API/${repo#mitstack-eu/}/prs.json" | answer ;;
      create) echo "https://github.com/$repo/pull/100" ;;
      merge|close) ;;
      *) echo "fake gh: no answer for pr ${args[1]}" >&2; exit 3 ;;
    esac ;;
  *) echo "fake gh: no answer for ${args[0]}" >&2; exit 3 ;;
esac
FAKE
chmod +x "$BIN/gh"

# new_kit <name> <tag>... publishes a kit module whose every tag holds the package kit.
new_kit() {
  local name=$1 w="$WORK/$1" tag; shift
  git init -q -b main "$w"
  printf 'module github.com/mitstack-eu/%s\n\ngo 1.21\n' "$name" >"$w/go.mod"
  printf 'package kit\n\n// V names the kit.\nconst V = 1\n' >"$w/kit.go"
  git -C "$w" add -A
  git -C "$w" commit -q -m seed
  for tag in "$@"; do
    git -C "$w" commit -q --allow-empty -m "$tag"
    git -C "$w" tag "$tag"
  done
  git clone -q --bare "$w" "$ORG/$name"
}

# add_nested_module <kit> <dir> <version>... adds a module under dir, tagged dir/version for each version.
add_nested_module() {
  local kit=$1 dir=$2 w="$WORK/$1" v; shift 2
  mkdir -p "$w/$dir"
  printf 'module github.com/mitstack-eu/%s/%s\n\ngo 1.21\n' "$kit" "$dir" >"$w/$dir/go.mod"
  printf 'package %s\n\n// V names the module.\nconst V = 1\n' "${dir##*/}" >"$w/$dir/mod.go"
  git -C "$w" add -A
  git -C "$w" commit -q -m "$dir"
  for v in "$@"; do
    git -C "$w" tag "$dir/$v"
  done
  git -C "$w" push -q "$ORG/$kit" --tags main
}

# new_block <name> <module@version>... publishes a block repository whose go.mod requires each module and whose code imports it.
new_block() {
  local name=$1 w="$WORK/$1" req mod ver i=0; shift
  git init -q -b main "$w"
  printf 'module github.com/mitstack-eu/%s\n\ngo 1.21\n' "$name" >"$w/go.mod"
  {
    printf 'package main\n\nimport (\n'
    for req in "$@"; do
      i=$((i + 1))
      printf '\tm%d "%s"\n' "$i" "${req%@*}"
    done
    printf ')\n\nfunc main() {\n'
    i=0
    for req in "$@"; do
      i=$((i + 1))
      printf '\t_ = m%d.V\n' "$i"
    done
    printf '}\n'
  } >"$w/main.go"
  for req in "$@"; do
    mod=${req%@*} ver=${req#*@}
    (cd "$w" && go mod edit -require="$mod@$ver")
  done
  (cd "$w" && go mod tidy) || { echo "fixture: go mod tidy failed in $name"; exit 1; }
  cat >"$w/manifest.yaml" <<'YAML'
apiVersion: mitstack.dev/v1alpha
kind: Block
metadata:
  id: fixture-block
spec:
  dependencies:
    - name: fixture-dependency
      version: ">=1.0"
  version: 1.4.2
  releaseClass: feature
  releaseNote: >-
    1.4.2: the block answers its health probe
    on a second port.
  endpoint: https://fixture.example.invalid/hooks
YAML
  mkdir -p "$w/.github/workflows"
  cat >"$w/.github/workflows/ci.yml" <<'YAML'
name: Block CI
on: [pull_request]
jobs:
  block:
    uses: mitstack-eu/block-kit/.github/workflows/publish-block.yml@v0.101.0
    with:
      block-id: fixture-block
      kit-ref: v0.101.0
YAML
  git -C "$w" add -A
  git -C "$w" commit -q -m seed
  git clone -q --bare "$w" "$ORG/$name"
  mkdir -p "$API/$name"
  printf '{"full_name":"mitstack-eu/%s","default_branch":"main","allow_auto_merge":true,"archived":false}\n' "$name" >"$API/$name/repo.json"
  printf '{"name":"main","protected":true,"protection":{"enabled":true,"required_status_checks":{"enforcement_level":"everyone","contexts":["block / conformance"],"checks":[{"context":"block / conformance","app_id":15368}]}}}\n' >"$API/$name/branch.json"
  echo '[]' >"$API/$name/prs.json"
}

# commit_fixture <name> <message> commits the working copy of a fixture repository and publishes it to its bare remote.
commit_fixture() {
  git -C "$WORK/$1" add -A
  git -C "$WORK/$1" commit -q -m "$2"
  git -C "$WORK/$1" push -q "$ORG/$1" --tags main
}

# no_required_check <name> leaves the repository's main with no status check required.
no_required_check() {
  echo '{"name":"main","protected":false,"protection":{"enabled":false,"required_status_checks":{"enforcement_level":"off","contexts":[],"checks":[]}}}' >"$API/$1/branch.json"
}

new_kit block-kit v0.101.0 v0.102.0 v0.103.0
add_nested_module block-kit helpers/healthz v0.1.0
new_kit talos-cluster-kit v0.238.0 v0.239.0
add_nested_module talos-cluster-kit operator v0.238.0 v0.239.0

new_block requires-kit github.com/mitstack-eu/block-kit@v0.101.0 github.com/mitstack-eu/block-kit/helpers/healthz@v0.1.0
new_block requires-only-healthz github.com/mitstack-eu/block-kit/helpers/healthz@v0.1.0
new_block already-past github.com/mitstack-eu/block-kit@v0.103.0
new_block no-required-check github.com/mitstack-eu/block-kit@v0.101.0
no_required_check no-required-check
# A repository whose only required check comes from a ruleset is checked, and one whose ruleset requires no check is not.
new_block ruleset-check github.com/mitstack-eu/block-kit@v0.101.0
no_required_check ruleset-check
echo '[{"type":"pull_request","parameters":{}},{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"block / conformance"}],"strict_required_status_checks_policy":false}}]' >"$API/ruleset-check/rules.json"
new_block ruleset-without-check github.com/mitstack-eu/block-kit@v0.101.0
no_required_check ruleset-without-check
echo '[{"type":"pull_request","parameters":{}},{"type":"deletion"}]' >"$API/ruleset-without-check/rules.json"
new_block auto-merge-off github.com/mitstack-eu/block-kit@v0.101.0
printf '{"full_name":"mitstack-eu/auto-merge-off","default_branch":"main","allow_auto_merge":false,"archived":false}\n' >"$API/auto-merge-off/repo.json"
new_block holds-older-bump github.com/mitstack-eu/block-kit@v0.101.0
echo '[{"number":7,"headRefName":"kit-bump/block-kit-v0.101.5"},{"number":8,"headRefName":"feature/MIT-1-unrelated"},{"number":9,"headRefName":"kit-bump/block-kit-0x-v0.1.0"}]' >"$API/holds-older-bump/prs.json"
new_block talos-block github.com/mitstack-eu/block-kit@v0.102.0 github.com/mitstack-eu/talos-cluster-kit@v0.238.0 github.com/mitstack-eu/talos-cluster-kit/operator@v0.238.0
new_block no-go-mod-requirement
new_block archived-block github.com/mitstack-eu/block-kit@v0.101.0
printf '{"full_name":"mitstack-eu/archived-block","default_branch":"main","allow_auto_merge":true,"archived":true}\n' >"$API/archived-block/repo.json"

# A kit-ref written in quotes moves like a bare one.
sed -i 's/^      kit-ref: v0.101.0$/      kit-ref: "v0.101.0"/' "$WORK/holds-older-bump/.github/workflows/ci.yml"
commit_fixture holds-older-bump "quote kit-ref"

# An exclude block above the requirement names an older kit release the repository does not require.
sed -i 's/^go 1.21$/go 1.21\n\nexclude (\n\tgithub.com\/mitstack-eu\/block-kit v0.101.0\n)/' "$WORK/already-past/go.mod"
commit_fixture already-past "exclude an old kit release"

# A repository that requires the kit but is no block carries no manifest.yaml.
new_block no-manifest github.com/mitstack-eu/block-kit@v0.101.0
git -C "$WORK/no-manifest" rm -q manifest.yaml
commit_fixture no-manifest "no manifest"

# A block pinned to an untagged kit commit after v0.103.0 requires the pseudo-version Go gives it, which sorts below v0.103.1.
git -C "$WORK/block-kit" commit -q --allow-empty -m "untagged"
PSEUDO="v0.103.1-0.$(TZ=UTC git -C "$WORK/block-kit" log -1 --format=%cd --date=format-local:%Y%m%d%H%M%S)-$(git -C "$WORK/block-kit" rev-parse --short=12 HEAD)"
git -C "$WORK/block-kit" commit -q --allow-empty -m "v0.103.1"
git -C "$WORK/block-kit" tag v0.103.1
git -C "$WORK/block-kit" push -q "$ORG/block-kit" --tags main
new_block on-pseudo-version "github.com/mitstack-eu/block-kit@$PSEUDO"

mkdir -p "$API/block-kit" "$API/talos-cluster-kit"
printf '{"full_name":"mitstack-eu/%s","default_branch":"main","allow_auto_merge":false,"archived":false}\n' block-kit >"$API/block-kit/repo.json"
printf '{"full_name":"mitstack-eu/%s","default_branch":"main","allow_auto_merge":false,"archived":false}\n' talos-cluster-kit >"$API/talos-cluster-kit/repo.json"

{
  printf '{"total_count":15,"repositories":['
  sep=""
  for name in block-kit talos-cluster-kit requires-kit requires-only-healthz already-past no-required-check ruleset-check ruleset-without-check auto-merge-off holds-older-bump talos-block no-go-mod-requirement no-manifest on-pseudo-version archived-block; do
    archived=false
    [ "$name" != archived-block ] || archived=true
    printf '%s{"full_name":"mitstack-eu/%s","name":"%s","default_branch":"main","archived":%s}' "$sep" "$name" "$name" "$archived"
    sep=","
  done
  printf ']}\n'
} >"$API/installation.json"

BUMP="kit-bump/block-kit-v0.102.0"

# --- a block-kit release ---------------------------------------------------
OUT="$(bash "$SCRIPT" --module github.com/mitstack-eu/block-kit --version v0.102.0 2>&1)"
check "a block-kit release that opens bumps and names refusals exits 0" 0 $?

# A block repository requiring block-kit v0.101.0 gets one bump with auto-merge armed.
assert_branch_file_has "the bump raises the kit requirement" requires-kit "$BUMP" go.mod $'\tgithub.com/mitstack-eu/block-kit v0.102.0'
assert_branch_file_has "the bump leaves another module of the kit where it was" requires-kit "$BUMP" go.mod $'\tgithub.com/mitstack-eu/block-kit/helpers/healthz v0.1.0'
assert_branch_file_contains "the bump records the new release's checksum" requires-kit "$BUMP" go.sum "github.com/mitstack-eu/block-kit v0.102.0 h1:"
assert_branch_file_lacks "the bump drops the old release's checksum" requires-kit "$BUMP" go.sum "github.com/mitstack-eu/block-kit v0.101.0 h1:"
assert_branch_file_has "the bump raises the block's patch version" requires-kit "$BUMP" manifest.yaml "  version: 1.4.3"
assert_branch_file_has "the bump names its release a correctness fix" requires-kit "$BUMP" manifest.yaml "  releaseClass: correctness-fix"
assert_branch_file_contains "the release note opens with the new version and names the kit release" requires-kit "$BUMP" manifest.yaml "1.4.3: the block builds on block-kit v0.102.0"
assert_branch_file_lacks "the old release note is replaced" requires-kit "$BUMP" manifest.yaml "on a second port"
assert_branch_file_has "the key after the release note survives" requires-kit "$BUMP" manifest.yaml "  endpoint: https://fixture.example.invalid/hooks"
assert_branch_file_has "a version key nested under spec stays as it was" requires-kit "$BUMP" manifest.yaml '      version: ">=1.0"'
assert_branch_file_contains "the bump moves the kit workflow's ref" requires-kit "$BUMP" .github/workflows/ci.yml "uses: mitstack-eu/block-kit/.github/workflows/publish-block.yml@v0.102.0"
assert_branch_file_has "the bump moves kit-ref with it" requires-kit "$BUMP" .github/workflows/ci.yml "      kit-ref: v0.102.0"
assert_branch_file_lacks "no workflow line names the old kit release" requires-kit "$BUMP" .github/workflows/ci.yml "v0.101.0"
assert_gh_called "a pull request opens from the bump branch onto main" "pr create" "mitstack-eu/requires-kit" "--head $BUMP" "--base main"
assert_gh_called "auto-merge is armed on it as a squash" "pr merge" "https://github.com/mitstack-eu/requires-kit/pull/100" "--auto" "--squash"
assert_out_contains "the run names the pull request it opened" "opened https://github.com/mitstack-eu/requires-kit/pull/100"

# A repository requiring only block-kit/helpers/healthz gets no pull request when the main kit module releases.
assert_no_bump_branch "a repository requiring only another module of the kit gets no branch" requires-only-healthz
assert_gh_not_called "a repository requiring only another module of the kit gets no pull request" "pr create" "mitstack-eu/requires-only-healthz"

# A repository already past the release gets no pull request.
assert_no_bump_branch "a repository already past the release gets no branch" already-past
assert_gh_not_called "a repository already past the release gets no pull request" "pr create" "mitstack-eu/already-past"
assert_out_contains "the run says the repository is already past the release" "up to date: mitstack-eu/already-past requires github.com/mitstack-eu/block-kit v0.103.0"

# A repository whose main requires no status check gets no pull request, and the job names it.
assert_no_bump_branch "a repository whose main requires no check gets no branch" no-required-check
assert_gh_not_called "a repository whose main requires no check gets no pull request" "pr create" "mitstack-eu/no-required-check"
assert_out_contains "the run names the repository whose main requires no check as refused" "refused: mitstack-eu/no-required-check"
assert_out_contains "the refusal says why" "requires no status check"

# A ruleset's required check counts like branch protection's, and a ruleset requiring none leaves the branch unchecked.
assert_gh_called "a repository whose only required check comes from a ruleset gets its pull request" "pr create" "mitstack-eu/ruleset-check" "--head $BUMP"
assert_no_bump_branch "a repository whose ruleset requires no check gets no branch" ruleset-without-check
assert_out_contains "the run names the repository whose ruleset requires no check as refused" "refused: mitstack-eu/ruleset-without-check"

# A repository with auto-merge switched off gets no pull request, and the job names it.
assert_no_bump_branch "a repository with auto-merge off gets no branch" auto-merge-off
assert_out_contains "the run names the repository with auto-merge off as refused" "refused: mitstack-eu/auto-merge-off"

# A repository holding an open bump for an older kit release has it closed, and one for the newer release replaces it.
assert_gh_called "the older bump is closed" "pr close 7" "mitstack-eu/holds-older-bump"
assert_gh_not_called "a pull request that is no bump stays open" "pr close 8"
assert_gh_not_called "a bump of a nested module whose directory starts with a digit stays open" "pr close 9"
assert_gh_called "a bump for the newer release replaces it" "pr create" "mitstack-eu/holds-older-bump" "--head $BUMP"
assert_branch_file_has "a quoted kit-ref moves to the new release" holds-older-bump "$BUMP" .github/workflows/ci.yml '      kit-ref: "v0.102.0"'
assert_gh_called "the search for an earlier bump of this release asks for its branch alone" "pr list" "mitstack-eu/holds-older-bump" "--head $BUMP"
assert_gh_called "the search for older bumps reads past the first page of open pull requests" "pr list" "mitstack-eu/holds-older-bump" "--limit"

# A repository requiring the kit with no manifest.yaml gets its go.mod raised alone.
assert_branch_file_has "a repository with no manifest has its kit requirement raised" no-manifest "$BUMP" go.mod "require github.com/mitstack-eu/block-kit v0.102.0"
assert_gh_called "a repository with no manifest gets its pull request" "pr create" "mitstack-eu/no-manifest" "--head $BUMP"
if branch_file no-manifest "$BUMP" manifest.yaml >/dev/null; then bad "a repository with no manifest gets no manifest.yaml"; else ok; fi

# An archived repository gets nothing, and the run names it as skipped.
assert_no_bump_branch "an archived repository gets no branch" archived-block
assert_gh_not_called "an archived repository gets no pull request" "pr create" "mitstack-eu/archived-block"
assert_out_contains "the run names the archived repository as skipped" "skipped (archived): mitstack-eu/archived-block"
assert_out_contains "the run's closing line counts the archived repository as skipped" "1 skipped"

# A repository already on the release and a repository requiring no kit get nothing.
assert_gh_not_called "the talos block, already on v0.102.0, gets no block-kit bump" "pr create" "mitstack-eu/talos-block"
assert_gh_not_called "a repository requiring no kit gets no pull request" "pr create" "mitstack-eu/no-go-mod-requirement"
assert_gh_not_called "the run never asks a repository outside the installation" "repos/mitstack-eu/mitstack/"

# --- a talos-cluster-kit release, whose operator module is tagged with it ---
TBUMP="kit-bump/talos-cluster-kit-v0.239.0"
: >"$LOG"
OUT="$(bash "$SCRIPT" --module github.com/mitstack-eu/talos-cluster-kit --sibling github.com/mitstack-eu/talos-cluster-kit/operator --version v0.239.0 2>&1)"
check "a talos-cluster-kit release exits 0" 0 $?
assert_branch_file_has "the bump raises talos-cluster-kit" talos-block "$TBUMP" go.mod $'\tgithub.com/mitstack-eu/talos-cluster-kit v0.239.0'
assert_branch_file_has "the bump raises the operator module released with it" talos-block "$TBUMP" go.mod $'\tgithub.com/mitstack-eu/talos-cluster-kit/operator v0.239.0'
assert_branch_file_has "the bump leaves block-kit where it was" talos-block "$TBUMP" go.mod $'\tgithub.com/mitstack-eu/block-kit v0.102.0'
assert_branch_file_contains "the block-kit workflow ref stays, since block-kit did not release" talos-block "$TBUMP" .github/workflows/ci.yml "publish-block.yml@v0.101.0"
assert_branch_file_contains "the release note names the talos-cluster-kit release" talos-block "$TBUMP" manifest.yaml "1.4.3: the block builds on talos-cluster-kit v0.239.0"
assert_gh_called "a talos-cluster-kit bump opens in the talos block" "pr create" "mitstack-eu/talos-block" "--head $TBUMP"
assert_gh_not_called "no block-kit repository gets a talos-cluster-kit bump" "pr create" "mitstack-eu/requires-kit"

# --- the same block-kit release run again, with one repository unreadable ---
: >"$LOG"
echo "[{\"number\":100,\"headRefName\":\"$BUMP\",\"url\":\"https://github.com/mitstack-eu/requires-kit/pull/100\"}]" >"$API/requires-kit/prs.json"
rm "$API/no-required-check/branch.json"
OUT="$(bash "$SCRIPT" --module github.com/mitstack-eu/block-kit --version v0.102.0 2>&1)"
check "a run where one repository cannot be read exits 1" 1 $?
assert_out_contains "the run names the bump an earlier run of the release opened" "already open: https://github.com/mitstack-eu/requires-kit/pull/100"
assert_gh_not_called "a repository holding this release's bump gets no second pull request" "pr create" "mitstack-eu/requires-kit"
assert_gh_called "auto-merge is armed again on the bump an earlier run opened" "pr merge" "https://github.com/mitstack-eu/requires-kit/pull/100" "--auto"
assert_out_contains "the run names the repository whose protection could not be read as failed" "failed: mitstack-eu/no-required-check"
assert_out_contains "the repositories after the failure are still judged" "refused: mitstack-eu/auto-merge-off"

# --- a release whose version an untagged commit's pseudo-version sorts below ---
: >"$LOG"
OUT="$(bash "$SCRIPT" --module github.com/mitstack-eu/block-kit --version v0.103.1 2>&1)"
assert_branch_file_has "a block on a pseudo-version below the release is bumped" on-pseudo-version "kit-bump/block-kit-v0.103.1" go.mod "require github.com/mitstack-eu/block-kit v0.103.1"

# --- failures a run must not read as success ---
new_block bad-manifest-version github.com/mitstack-eu/block-kit@v0.101.0
sed -i 's/^  version: 1.4.2$/  version: 1.4/' "$WORK/bad-manifest-version/manifest.yaml"
commit_fixture bad-manifest-version "a spec.version with no patch level"
new_block unreadable-protection github.com/mitstack-eu/block-kit@v0.101.0
echo '{"name":"main","protected":true}' >"$API/unreadable-protection/branch.json"
{
  printf '{"total_count":2,"repositories":['
  printf '{"full_name":"mitstack-eu/bad-manifest-version","name":"bad-manifest-version","default_branch":"main","archived":false},'
  printf '{"full_name":"mitstack-eu/unreadable-protection","name":"unreadable-protection","default_branch":"main","archived":false}'
  printf ']}\n'
} >"$API/installation.json"
: >"$LOG"
OUT="$(bash "$SCRIPT" --module github.com/mitstack-eu/block-kit --version v0.103.1 2>&1)"
check "a run where a block's manifest cannot be raised exits 1" 1 $?
assert_out_contains "the block whose manifest could not be raised is named as failed" "failed: mitstack-eu/bad-manifest-version"
assert_gh_not_called "a block whose manifest could not be raised gets no pull request" "pr create" "mitstack-eu/bad-manifest-version"
assert_out_contains "a branch read that carries no protection is named as failed" "failed: mitstack-eu/unreadable-protection"
if grep -qF "refused: mitstack-eu/unreadable-protection" <<<"$OUT"; then
  bad "a branch read that carries no protection is not taken for a branch requiring no check"
else ok; fi

echo '{"total_count":0,"repositories":[]}' >"$API/installation.json"
OUT="$(bash "$SCRIPT" --module github.com/mitstack-eu/block-kit --version v0.103.1 2>&1)"
check "a run whose installation reaches no repository exits 1" 1 $?
assert_out_contains "the run says the installation reaches no repository" "the installation reaches no repository"

# --- an installation reaching only archived repositories ---
{
  printf '{"total_count":2,"repositories":['
  printf '{"full_name":"mitstack-eu/archived-block","name":"archived-block","default_branch":"main","archived":true},'
  printf '{"full_name":"mitstack-eu/second-archived","name":"second-archived","default_branch":"main","archived":true}'
  printf ']}\n'
} >"$API/installation.json"
: >"$LOG"
OUT="$(bash "$SCRIPT" --module github.com/mitstack-eu/block-kit --version v0.103.1 2>&1)"
check "a run whose installation reaches only archived repositories exits 0" 0 $?
assert_out_contains "the run names the first archived repository as skipped" "skipped (archived): mitstack-eu/archived-block"
assert_out_contains "the run names the second archived repository as skipped" "skipped (archived): mitstack-eu/second-archived"
assert_out_contains "the closing line counts both as skipped and nothing else" "open-kit-bumps: block-kit v0.103.1: 0 opened, 0 up to date, 0 refused, 2 skipped, 0 failed"
assert_gh_not_called "an archived repository's go.mod is never read" "contents/go.mod"

# --- input refused where it enters ---
OUT="$(bash "$SCRIPT" --module github.com/mitstack-eu/block-kit --version 0.102.0 2>&1)"
check "a version without its v is refused" 2 $?
assert_out_contains "the refusal names the version" "0.102.0"

OUT="$(bash "$SCRIPT" --version v0.102.0 2>&1)"
check "a run naming no module is refused" 2 $?

OUT="$(bash "$SCRIPT" --module 'github.com/mitstack-eu/block-kit;rm' --version v0.102.0 2>&1)"
check "a module path outside the module path shape is refused" 2 $?

# --- the repositories the App's token may reach ---
# token_list <list> runs --token-repositories on list, leaving the printed list in LIST, both streams in OUT and the exit status in STATUS.
token_list() {
  local err="$ROOT/token-list.err"
  LIST="$(MITSTACK_KIT_BUMP_REPOSITORIES="$1" bash "$SCRIPT" --token-repositories 2>"$err")"
  STATUS=$?
  OUT="$LIST"$'\n'"$(cat "$err")"
}

OUT="$(env -u MITSTACK_KIT_BUMP_REPOSITORIES bash "$SCRIPT" --token-repositories 2>&1)"
check "an unset list of repositories is refused" 2 $?
assert_out_contains "the refusal of an unset list says it names no repository" "MITSTACK_KIT_BUMP_REPOSITORIES names no repository"

OUT="$(MITSTACK_KIT_BUMP_REPOSITORIES=$' , ,\n ,' bash "$SCRIPT" --token-repositories 2>&1)"
check "a list of only spaces and commas is refused" 2 $?
assert_out_contains "the refusal of a blank list says it names no repository" "MITSTACK_KIT_BUMP_REPOSITORIES names no repository"

OUT="$(MITSTACK_KIT_BUMP_REPOSITORIES='first-block,*' bash "$SCRIPT" --token-repositories 2>&1)"
check "a wildcard in the list is refused" 2 $?
assert_out_contains "the refusal names the wildcard as no bare repository name" "'*' is not a bare repository name"

OUT="$(MITSTACK_KIT_BUMP_REPOSITORIES='mitstack-eu/first-block' bash "$SCRIPT" --token-repositories 2>&1)"
check "a name carrying its owner is refused" 2 $?
assert_out_contains "the refusal names the name with a slash" "'mitstack-eu/first-block' is not a bare repository name"

OUT="$(MITSTACK_KIT_BUMP_REPOSITORIES=$'first-block, second-block\nthird_block  fourth.block,' bash "$SCRIPT" --token-repositories 2>&1)"
check "a list in mixed separators is accepted" 0 $?
if [ "$OUT" = "first-block,second-block,third_block,fourth.block" ]; then ok; else
  bad "a list in mixed separators is printed comma-joined: got '$OUT'"
fi

# A name bash's echo reads as an option would print nothing and hand the token action an empty list.
for entry in -n -e -E -ne; do
  token_list "$entry"
  check "a list of only $entry is refused" 2 "$STATUS"
  assert_out_contains "the refusal names $entry as no bare repository name" "'$entry' is not a bare repository name"
  if [ -z "$LIST" ]; then ok; else bad "a list of only $entry prints no list: got '$LIST'"; fi
done

token_list -block
check "a name starting with a hyphen is refused" 2 "$STATUS"
assert_out_contains "the refusal names the name starting with a hyphen" "'-block' is not a bare repository name"

for entry in . ..; do
  token_list "$entry"
  check "the name $entry is refused" 2 "$STATUS"
  assert_out_contains "the refusal names $entry as no bare repository name" "'$entry' is not a bare repository name"
done

token_list .github
check "a name starting with a dot, such as .github, is accepted" 0 "$STATUS"
if [ "$LIST" = .github ]; then ok; else bad "the list .github is printed as it is: got '$LIST'"; fi

echo "open-kit-bumps_test: $pass passed, $fail failed"
[ "$fail" -eq 0 ]
