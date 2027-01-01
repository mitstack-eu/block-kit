#!/usr/bin/env bash
# A kit release plans with a read-only token the bump each installed repository owes, opens it with a write token reaching only those repositories, and names none of them in its output.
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
GO_LOG="$ROOT/go.log"
WORK="$ROOT/work"
mkdir -p "$ORG" "$API" "$BIN" "$WORK"
: >"$LOG"
: >"$GO_LOG"

# Every clone, push and go module fetch of github.com/mitstack-eu reaches the bare remotes instead.
export GIT_CONFIG_COUNT=1
export GIT_CONFIG_KEY_0="url.file://$ORG/.insteadOf"
export GIT_CONFIG_VALUE_0="https://github.com/mitstack-eu/"
export GIT_ALLOW_PROTOCOL=file:https
export GOPROXY=direct GOSUMDB=off GOTOOLCHAIN=local GOWORK=off GOFLAGS=-modcacherw
export GOMODCACHE="$ROOT/modcache"
export FAKE_GH_LOG="$LOG" FAKE_GH_API="$API" FAKE_GH_ORG="$ORG" TOOL_LOGS="$ROOT"
export PATH="$BIN:$PATH"

# shellcheck source=scripts/testlib-assert.sh
. "$HERE/testlib-assert.sh"

# log_has_line <file> <needle>... succeeds when one line of file holds every needle.
log_has_line() {
  local file=$1 line needle; shift
  while IFS= read -r line; do
    for needle in "$@"; do
      [[ "$line" == *"$needle"* ]] || continue 2
    done
    return 0
  done <"$file"
  return 1
}

# assert_log <file> held|absent <desc> <needle>... succeeds when a line of file holds every needle, or when none does.
assert_log() {
  local file=$1 want=$2 desc=$3 got=absent; shift 3
  if log_has_line "$file" "$@"; then got=held; fi
  if [ "$got" = "$want" ]; then ok; else
    bad "$desc: the line holding $* is $got from ${file##*/}"
    indent <"$file"
  fi
}
assert_gh_called() { assert_log "$LOG" held "$@"; }
assert_gh_not_called() { assert_log "$LOG" absent "$@"; }

# branch_file <repo> <branch> <path> prints the file as the pushed branch holds it.
branch_file() {
  git --git-dir="$ORG/$1" show "$2:$3" 2>/dev/null
}

# assert_branch_file has|contains|lacks <desc> <repo> <branch> <path> <text> checks the pushed file for text as an exact line, anywhere, or nowhere.
assert_branch_file() {
  local how=$1 body found=contains; shift
  body="$(branch_file "$2" "$3" "$4")"
  if [ "$how" = has ]; then grep -qxF -- "$5" <<<"$body" && found=has; else grep -qF -- "$5" <<<"$body" || found=lacks; fi
  if [ "$found" = "$how" ]; then ok; else
    bad "$1: $2 $3:$4 does not satisfy $how '$5'"
    indent <<<"$body"
  fi
}
assert_branch_file_has() { assert_branch_file has "$@"; }
assert_branch_file_contains() { assert_branch_file contains "$@"; }
assert_branch_file_lacks() { assert_branch_file lacks "$@"; }

assert_no_bump_branch() { # assert_no_bump_branch <desc> <repo>
  local branches
  branches="$(git --git-dir="$ORG/$2" for-each-ref --format='%(refname:short)' refs/heads/kit-bump)"
  if [ -z "$branches" ]; then ok; else bad "$1: $2 holds bump branches: $branches"; fi
}

# The fake gh logs each call after the token it holds and answers from $FAKE_GH_API, reading go.mod from the bare remote as the contents API would.
cat >"$BIN/gh" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
printf '%s %s\n' "${GH_TOKEN:-<no token>}" "$*" >>"$FAKE_GH_LOG"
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
    installation/repositories)
      [ -f "$FAKE_GH_API/installation.json" ] || { echo "gh: Bad credentials (HTTP 401)" >&2; exit 1; }
      cat "$FAKE_GH_API/installation.json" ;;
    repos/mitstack-eu/*/contents/go.mod\?ref=*)
      name=${path#repos/mitstack-eu/}; name=${name%%/*}
      [ ! -f "$FAKE_GH_API/$name/contents-fails" ] || { echo "gh: Server Error (HTTP 500)" >&2; exit 1; }
      git --git-dir="$FAKE_GH_ORG/$name" show "${path##*ref=}:go.mod" >/dev/null 2>&1 || missing
      jq -n --arg c "$(git --git-dir="$FAKE_GH_ORG/$name" show "${path##*ref=}:go.mod" | base64 -w0)" '{content: $c, encoding: "base64"}' ;;
    repos/mitstack-eu/*/rules/branches/*)
      name=${path#repos/mitstack-eu/}; name=${name%%/*}
      if [ -f "$FAKE_GH_API/$name/rules.json" ]; then cat "$FAKE_GH_API/$name/rules.json"; else echo '[]'; fi ;;
    repos/mitstack-eu/*/branches/*)
      name=${path#repos/mitstack-eu/}; name=${name%%/*}
      [ -f "$FAKE_GH_API/$name/branch.json" ] || missing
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
      # gh names the pull request's repository on stderr when it arms auto-merge.
      merge) echo "! Pull request ${repo:-${args[2]}} will be automatically merged" >&2 ;;
      close) ;;
      *) echo "fake gh: no answer for pr ${args[1]}" >&2; exit 3 ;;
    esac ;;
  *) echo "fake gh: no answer for ${args[0]}" >&2; exit 3 ;;
esac
FAKE
chmod +x "$BIN/gh"

# The go and git wrappers log the token each command holds, since both reach a private repository with the credential of the command running them.
cat >"$BIN/go" <<'FAKE'
#!/usr/bin/env bash
printf '%s %s\n' "${GH_TOKEN:-<no token>}" "$*" >>"$TOOL_LOGS/${0##*/}.log"
exec env PATH="${PATH#*:}" "${0##*/}" "$@"
FAKE
chmod +x "$BIN/go"
cp "$BIN/go" "$BIN/git"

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
  mkdir -p "$API/$name"
  printf '{"full_name":"mitstack-eu/%s","default_branch":"main","allow_auto_merge":false,"archived":false}\n' "$name" >"$API/$name/repo.json"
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

# install_app_on <name>... writes the installation's listing, giving each repository the numeric id ID holds for it and the archived flag its repo.json holds.
declare -A ID
NEXT_ID=4100
INSTALLED=()
install_app_on() {
  local name sep="" archived
  {
    printf '{"total_count":%d,"repositories":[' "$#"
    for name in "$@"; do
      [ -n "${ID[$name]:-}" ] || { NEXT_ID=$((NEXT_ID + 1)); ID[$name]=$NEXT_ID; }
      archived=$(jq -r '.archived' "$API/$name/repo.json")
      printf '%s{"id":%d,"full_name":"mitstack-eu/%s","name":"%s","default_branch":"main","archived":%s,"private":true}' "$sep" "${ID[$name]}" "$name" "$name" "$archived"
      sep=","
    done
    printf ']}\n'
  } >"$API/installation.json"
  INSTALLED=("$@")
}

# release_run <argument>... plans the release with the read-only token and, when the plan names repositories, bumps them with the write token, as open-kit-bumps.yml does.
# It leaves both steps' streams in OUT, the plan's alone in PLAN_OUT, the job's exit in STATUS, the write token's repositories in REACH, the step summary in SUMMARY, and the released kit's repository in KIT.
release_run() {
  local plan="$ROOT/plan" output="$ROOT/github-output" summary="$ROOT/step-summary" plan_status bump_status=0 bump_out="" prev=""
  for arg in "$@"; do
    if [ "$prev" = --module ]; then KIT=${arg#github.com/mitstack-eu/}; KIT=${KIT%%/*}; fi
    prev=$arg
  done
  rm -rf "$plan"
  : >"$output"
  : >"$summary"
  : >"$LOG"
  : >"$GO_LOG"
  PLAN_OUT="$(GITHUB_OUTPUT="$output" GITHUB_STEP_SUMMARY="$summary" GH_TOKEN=fake-read-token bash "$SCRIPT" --plan "$plan" "$@" 2>&1)"
  plan_status=$?
  REACH="$(sed -n 's/^repositories=//p' "$output")"
  if [ -n "$REACH" ]; then
    bump_out="$(GITHUB_STEP_SUMMARY="$summary" GH_TOKEN=fake-write-token MODULE_READ_TOKEN=fake-read-token bash "$SCRIPT" --bump "$plan" 2>&1)"
    bump_status=$?
  fi
  OUT="$PLAN_OUT"$'\n'"$bump_out"
  STATUS=$((plan_status > bump_status ? plan_status : bump_status))
  SUMMARY="$(cat "$summary")"
}

assert_reach() { # assert_reach <desc> <comma-joined names, sorted>
  local got
  got="$(tr , '\n' <<<"$REACH" | sort | paste -sd, -)"
  if [ "$got" = "$2" ]; then ok; else bad "$1: the write token's repositories are '$got', want '$2'"; fi
}

# assert_names_hidden <desc> succeeds when the plan masks every listed name but the released kit's own before any other line, and no other output line or step summary line names one.
assert_names_hidden() {
  local name leaks=""
  for name in "${INSTALLED[@]}"; do
    [ "$name" != "$KIT" ] || continue
    grep -qxF -- "::add-mask::$name" <<<"$PLAN_OUT" || leaks+=" $name (unmasked)"
    if grep -v '^::add-mask::' <<<"$OUT" | grep -qF -- "$name"; then leaks+=" $name"; fi
    if grep -qF -- "$name" <<<"$SUMMARY"; then leaks+=" $name (in the summary)"; fi
  done
  awk '!/^::add-mask::/ { other = 1 } /^::add-mask::/ && other { late = 1 } END { exit late }' <<<"$PLAN_OUT" || leaks+=" a name masked after another line"
  if [ -z "$leaks" ]; then ok; else
    bad "$1: the run leaks$leaks"
    indent <<<"$OUT"
  fi
}

# assert_only_installed_asked <desc> succeeds when every repository gh is asked about is one the installation lists.
assert_only_installed_asked() {
  local asked name strays=""
  asked="$(grep -oE '(repos/|--repo )mitstack-eu/[A-Za-z0-9._-]+' "$LOG" | sed 's#.*mitstack-eu/##' | sort -u)"
  for name in $asked; do
    [[ " ${INSTALLED[*]} " == *" $name "* ]] || strays+=" $name"
  done
  if [ -z "$strays" ]; then ok; else bad "$1: gh was asked about$strays"; indent <"$LOG"; fi
}

new_kit block-kit v0.101.0 v0.102.0 v0.103.0
add_nested_module block-kit helpers/healthz v0.1.0
new_kit other-kit v0.238.0 v0.239.0
add_nested_module other-kit operator v0.238.0 v0.239.0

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
new_block other-kit-block github.com/mitstack-eu/block-kit@v0.102.0 github.com/mitstack-eu/other-kit@v0.238.0 github.com/mitstack-eu/other-kit/operator@v0.238.0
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

install_app_on block-kit other-kit requires-kit requires-only-healthz already-past no-required-check ruleset-check ruleset-without-check auto-merge-off holds-older-bump other-kit-block no-go-mod-requirement no-manifest on-pseudo-version archived-block

BUMP="kit-bump/block-kit-v0.102.0"

# --- a block-kit release ---------------------------------------------------
release_run --module github.com/mitstack-eu/block-kit --version v0.102.0
check "a block-kit release that opens bumps and names refusals exits 0" 0 "$STATUS"

# The write token reaches each repository requiring an older release, and no other.
assert_reach "the write token reaches exactly the repositories requiring an older release" "auto-merge-off,holds-older-bump,no-manifest,no-required-check,requires-kit,ruleset-check,ruleset-without-check"

# The plan reads with the read-only token, the bump writes with the write token, and go fetches with the read-only one.
assert_gh_called "the plan lists the installation with the read-only token" "fake-read-token api" "installation/repositories"
assert_gh_called "the plan reads each go.mod with the read-only token" "fake-read-token api" "repos/mitstack-eu/requires-kit/contents/go.mod"
assert_gh_called "the bump opens its pull request with the write token" "fake-write-token pr create"
assert_gh_not_called "no pull request is read or touched through the read-only token" "fake-read-token pr "
assert_gh_not_called "the bump never lists the installation again" "fake-write-token" "installation/repositories"
assert_log "$GO_LOG" held "go get runs with the read-only token, which reaches every private module of the installation" "fake-read-token" "get github.com/mitstack-eu/block-kit@v0.102.0"
assert_log "$GO_LOG" absent "no go command holds the write token" "fake-write-token"
assert_only_installed_asked "the run asks gh about no repository the installation does not list"

# No repository's name reaches the run log or the step summary; a member reads each one's numeric id.
assert_names_hidden "a block-kit release"
OUT="$SUMMARY" assert_out_contains "the step summary carries the plan's closing line" "open-kit-bumps: block-kit v0.102.0: 15 listed, 7 to bump, 3 up to date, 1 skipped, 0 failed"
OUT="$SUMMARY" assert_out_contains "the step summary carries the bump's closing line" "open-kit-bumps: block-kit v0.102.0: 4 opened, 0 already open, 3 refused, 0 failed"
OUT="$SUMMARY" assert_out_contains "the step summary names a refused repository by its id" "refused: repository ${ID[auto-merge-off]}:"
if grep -qF '::add-mask::' <<<"$SUMMARY"; then bad "the step summary carries no mask command"; else ok; fi

# A block repository requiring block-kit v0.101.0 gets one bump with auto-merge armed.
assert_branch_file_has "the bump raises the kit requirement" requires-kit "$BUMP" go.mod $'\tgithub.com/mitstack-eu/block-kit v0.102.0'
assert_branch_file_has "the bump leaves another module of the kit where it was" requires-kit "$BUMP" go.mod $'\tgithub.com/mitstack-eu/block-kit/helpers/healthz v0.1.0'
assert_branch_file_contains "the bump records the new release's checksum" requires-kit "$BUMP" go.sum "github.com/mitstack-eu/block-kit v0.102.0 h1:"
assert_branch_file_lacks "the bump drops the old release's checksum" requires-kit "$BUMP" go.sum "github.com/mitstack-eu/block-kit v0.101.0 h1:"
assert_branch_file_has "the bump raises the block's patch version" requires-kit "$BUMP" manifest.yaml "  version: 1.4.3"
assert_branch_file_has "the bump names its release a correctness fix" requires-kit "$BUMP" manifest.yaml "  releaseClass: correctness-fix"
assert_branch_file_contains "the release note opens with the new version and names the kit release" requires-kit "$BUMP" manifest.yaml "1.4.3: the block builds on block-kit v0.102.0"
assert_branch_file_has "the release note is the one sentence blockverify's tests accept for a new version" requires-kit "$BUMP" manifest.yaml "    1.4.3: the block builds on block-kit v0.102.0, and its own code is unchanged."
assert_branch_file_lacks "the old release note is replaced" requires-kit "$BUMP" manifest.yaml "on a second port"
assert_branch_file_has "the key after the release note survives" requires-kit "$BUMP" manifest.yaml "  endpoint: https://fixture.example.invalid/hooks"
assert_branch_file_has "a version key nested under spec stays as it was" requires-kit "$BUMP" manifest.yaml '      version: ">=1.0"'
assert_branch_file_contains "the bump moves the kit workflow's ref" requires-kit "$BUMP" .github/workflows/ci.yml "uses: mitstack-eu/block-kit/.github/workflows/publish-block.yml@v0.102.0"
assert_branch_file_has "the bump moves kit-ref with it" requires-kit "$BUMP" .github/workflows/ci.yml "      kit-ref: v0.102.0"
assert_branch_file_lacks "no workflow line names the old kit release" requires-kit "$BUMP" .github/workflows/ci.yml "v0.101.0"
assert_gh_called "a pull request opens from the bump branch onto main" "pr create" "mitstack-eu/requires-kit" "--head $BUMP" "--base main"
assert_gh_called "auto-merge is armed on it as a squash" "pr merge" "https://github.com/mitstack-eu/requires-kit/pull/100" "--auto" "--squash"
assert_out_contains "the run names the pull request it opened by its repository's id and its number" "opened: repository ${ID[requires-kit]}, pull request #100"

# A repository requiring only block-kit/helpers/healthz gets no pull request when the main kit module releases.
assert_no_bump_branch "a repository requiring only another module of the kit gets no branch" requires-only-healthz
assert_gh_not_called "a repository requiring only another module of the kit gets no pull request" "pr create" "mitstack-eu/requires-only-healthz"

# A repository already past the release gets no pull request.
assert_no_bump_branch "a repository already past the release gets no branch" already-past
assert_gh_not_called "a repository already past the release gets no pull request" "pr create" "mitstack-eu/already-past"
assert_out_contains "the run says the repository is already past the release" "up to date: repository ${ID[already-past]} requires github.com/mitstack-eu/block-kit v0.103.0"

# A repository whose main requires no status check gets no pull request, and the job names it.
assert_no_bump_branch "a repository whose main requires no check gets no branch" no-required-check
assert_gh_not_called "a repository whose main requires no check gets no pull request" "pr create" "mitstack-eu/no-required-check"
assert_out_contains "the run names the repository whose main requires no check as refused, saying why" "refused: repository ${ID[no-required-check]}: its main branch requires no status check"

# A ruleset's required check counts like branch protection's, and a ruleset requiring none leaves the branch unchecked.
assert_gh_called "a repository whose only required check comes from a ruleset gets its pull request" "pr create" "mitstack-eu/ruleset-check" "--head $BUMP"
assert_no_bump_branch "a repository whose ruleset requires no check gets no branch" ruleset-without-check
assert_out_contains "the run names the repository whose ruleset requires no check as refused" "refused: repository ${ID[ruleset-without-check]}:"

# A repository with auto-merge switched off gets no pull request, and the job names it.
assert_no_bump_branch "a repository with auto-merge off gets no branch" auto-merge-off
assert_out_contains "the run names the repository with auto-merge off as refused" "refused: repository ${ID[auto-merge-off]}: auto-merge is switched off"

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
assert_out_contains "the run names the archived repository as skipped" "skipped (archived): repository ${ID[archived-block]}"

# A repository already on the release, one requiring no kit and the kits themselves get nothing.
assert_gh_not_called "the block already on v0.102.0 gets no block-kit bump" "pr create" "mitstack-eu/other-kit-block"
assert_gh_not_called "a repository requiring no kit gets no pull request" "pr create" "mitstack-eu/no-go-mod-requirement"
assert_no_bump_branch "the released kit's own repository gets no branch" block-kit

# --- another kit's release, whose operator module is tagged with it ---------
TBUMP="kit-bump/other-kit-v0.239.0"
release_run --module github.com/mitstack-eu/other-kit --sibling github.com/mitstack-eu/other-kit/operator --version v0.239.0
check "another kit's release exits 0" 0 "$STATUS"
assert_reach "another kit's write token reaches only the block requiring it" "other-kit-block"
assert_branch_file_has "the bump raises the other kit" other-kit-block "$TBUMP" go.mod $'\tgithub.com/mitstack-eu/other-kit v0.239.0'
assert_branch_file_has "the bump raises the operator module released with it" other-kit-block "$TBUMP" go.mod $'\tgithub.com/mitstack-eu/other-kit/operator v0.239.0'
assert_branch_file_has "the bump leaves block-kit where it was" other-kit-block "$TBUMP" go.mod $'\tgithub.com/mitstack-eu/block-kit v0.102.0'
assert_branch_file_contains "the block-kit workflow ref stays, since block-kit did not release" other-kit-block "$TBUMP" .github/workflows/ci.yml "publish-block.yml@v0.101.0"
assert_branch_file_contains "the release note names the other kit's release" other-kit-block "$TBUMP" manifest.yaml "1.4.3: the block builds on other-kit v0.239.0"
assert_gh_called "the other kit's bump opens in the block requiring it" "pr create" "mitstack-eu/other-kit-block" "--head $TBUMP"
assert_gh_not_called "no block-kit repository gets the other kit's bump" "pr create" "mitstack-eu/requires-kit"
assert_names_hidden "another kit's release"

# --- the same block-kit release run again, with one repository unreadable ---
echo "[{\"number\":100,\"headRefName\":\"$BUMP\",\"url\":\"https://github.com/mitstack-eu/requires-kit/pull/100\"}]" >"$API/requires-kit/prs.json"
rm "$API/no-required-check/branch.json"
release_run --module github.com/mitstack-eu/block-kit --version v0.102.0
check "a run where one repository cannot be read exits 1" 1 "$STATUS"
assert_out_contains "the run names the bump an earlier run of the release opened" "already open: repository ${ID[requires-kit]}, pull request #100"
assert_gh_not_called "a repository holding this release's bump gets no second pull request" "pr create" "mitstack-eu/requires-kit"
assert_gh_called "auto-merge is armed again on the bump an earlier run opened" "pr merge" "https://github.com/mitstack-eu/requires-kit/pull/100" "--auto"
assert_out_contains "the run names the repository whose protection could not be read as failed" "failed: repository ${ID[no-required-check]}: its required checks or auto-merge setting could not be read"
assert_out_contains "the repositories after the failure are still judged" "refused: repository ${ID[auto-merge-off]}:"
assert_names_hidden "a run with a failure"

# --- a release whose version an untagged commit's pseudo-version sorts below ---
release_run --module github.com/mitstack-eu/block-kit --version v0.103.1
assert_branch_file_has "a block on a pseudo-version below the release is bumped" on-pseudo-version "kit-bump/block-kit-v0.103.1" go.mod "require github.com/mitstack-eu/block-kit v0.103.1"

# --- a repository calling the kit's actions at a release's commit ---
# The new release's tag is annotated, so the tag's own object is not the commit an action pin names.
git -C "$WORK/block-kit" commit -q --allow-empty -m "v0.104.0"
git -C "$WORK/block-kit" tag -a -m "v0.104.0" v0.104.0
git -C "$WORK/block-kit" commit -q --allow-empty -m "helpers/healthz v0.2.0"
git -C "$WORK/block-kit" tag helpers/healthz/v0.2.0
git -C "$WORK/block-kit" push -q "$ORG/block-kit" --tags main
commit_of() { git -C "$WORK/block-kit" rev-parse "$1^{commit}"; }
OLD_PIN="$(commit_of v0.101.0)"
NEW_PIN="$(commit_of v0.104.0)"
HEALTHZ_PIN="$(commit_of helpers/healthz/v0.1.0)"
CHECK=.github/workflows/check.yml

# actions_called_at <kit commit> <kit release> <healthz commit> <healthz tag> prints a workflow that calls the kit's actions by commit and no workflow of the kit, and its last four calls never move.
actions_called_at() {
  cat <<YAML
on: [workflow_call]
jobs:
  check:
    steps:
      - uses: mitstack-eu/block-kit/scripts/check-actions/open-check@$1 # $2
      - uses: "mitstack-eu/block-kit/actions/nested/deep@$1" # $2 the kit go.mod requires
      - uses: mitstack-eu/block-kit/helpers/healthz/act@$3 # $4
      - uses: mitstack-eu/block-kit/scripts/held-back@$OLD_PIN # v0.100.0
      - uses: mitstack-eu/block-kit/scripts/first-tag@$OLD_PIN # v0.1.0
      - uses: mitstack-eu/other-kit/scripts/check-actions/open-check@$OLD_PIN # v0.101.0
      - uses: elsewhere/block-kit/scripts/check-actions/open-check@$OLD_PIN # v0.101.0
YAML
}
for name in calls-actions calls-actions-late; do
  new_block "$name" github.com/mitstack-eu/block-kit@v0.101.0 github.com/mitstack-eu/block-kit/helpers/healthz@v0.1.0
  actions_called_at "$OLD_PIN" v0.101.0 "$HEALTHZ_PIN" helpers/healthz/v0.1.0 >"$WORK/$name/$CHECK"
  commit_fixture "$name" "call the kit's actions"
done

# assert_actions_called_at <desc> <branch> <actions_called_at argument>... compares the whole workflow a bump pushed.
assert_actions_called_at() {
  local OUT
  OUT="$(diff <(actions_called_at "${@:3}") <(branch_file calls-actions "$2" "$CHECK"))"
  check "$1" 0 $?
}
install_app_on calls-actions
release_run --module github.com/mitstack-eu/block-kit --version v0.104.0
ABUMP="kit-bump/block-kit-v0.104.0"
assert_actions_called_at "a kit release moves the actions called at the old release, and no other call" "$ABUMP" "$NEW_PIN" v0.104.0 "$HEALTHZ_PIN" helpers/healthz/v0.1.0
assert_log "$ROOT/git.log" held "the kit's own tag is read with the read-only token, which alone reaches a private kit" "fake-read-token ls-remote" "refs/tags/v0.104.0"
assert_branch_file_has "the kit workflow's ref moves in the same bump" calls-actions "$ABUMP" .github/workflows/ci.yml "      kit-ref: v0.104.0"
release_run --module github.com/mitstack-eu/block-kit/helpers/healthz --version v0.2.0
assert_actions_called_at "a nested module's release moves the action called at its own tag, and none at the kit's tag of the same number" kit-bump/block-kit-helpers-healthz-v0.2.0 "$OLD_PIN" v0.101.0 "$(commit_of helpers/healthz/v0.2.0)" helpers/healthz/v0.2.0

# go keeps a fetched release in its cache, so only the action pins miss a tag the kit's repository does not hold.
git --git-dir="$ORG/block-kit" tag -d v0.104.0 >/dev/null
install_app_on calls-actions-late requires-kit
release_run --module github.com/mitstack-eu/block-kit --version v0.104.0
check "a run that cannot read the new tag's commit exits 1" 1 "$STATUS"
assert_out_contains "the run names the tag whose commit it could not read" "the commit of block-kit's tag v0.104.0 could not be read"
assert_out_contains "the repository whose action pins could not move is named as failed" "failed: repository ${ID[calls-actions-late]}: the bump from v0.101.0 to v0.104.0 could not be opened"
assert_no_bump_branch "a repository whose action pins could not move gets no half-raised branch" calls-actions-late
assert_gh_not_called "a repository whose action pins could not move gets no pull request" "pr create" "mitstack-eu/calls-actions-late"
assert_gh_called "a repository that pins no action still gets its bump" "pr create" "mitstack-eu/requires-kit" "--head $ABUMP"
assert_names_hidden "a run that cannot read the new tag's commit"

# --- failures a run must not read as success ---
new_block bad-manifest-version github.com/mitstack-eu/block-kit@v0.101.0
sed -i 's/^  version: 1.4.2$/  version: 1.4/' "$WORK/bad-manifest-version/manifest.yaml"
commit_fixture bad-manifest-version "a spec.version with no patch level"
new_block unreadable-protection github.com/mitstack-eu/block-kit@v0.101.0
echo '{"name":"main","protected":true}' >"$API/unreadable-protection/branch.json"
install_app_on bad-manifest-version unreadable-protection
release_run --module github.com/mitstack-eu/block-kit --version v0.103.1
check "a run where a block's manifest cannot be raised exits 1" 1 "$STATUS"
assert_out_contains "the block whose manifest could not be raised is named as failed" "failed: repository ${ID[bad-manifest-version]}:"
assert_gh_not_called "a block whose manifest could not be raised gets no pull request" "pr create" "mitstack-eu/bad-manifest-version"
assert_out_contains "a branch read that carries no protection is named as failed" "failed: repository ${ID[unreadable-protection]}:"
if grep -qF "refused: repository ${ID[unreadable-protection]}" <<<"$OUT"; then bad "a branch read that carries no protection is not taken for a branch requiring no check"; else ok; fi
assert_names_hidden "a run whose bumps fail"

# A go.mod the plan cannot read fails the run, and the others still get their bump.
new_block unreadable-go-mod github.com/mitstack-eu/block-kit@v0.101.0
touch "$API/unreadable-go-mod/contents-fails"
echo '[]' >"$API/requires-kit/prs.json"
install_app_on unreadable-go-mod requires-kit
release_run --module github.com/mitstack-eu/block-kit --version v0.103.1
check "a run where one go.mod cannot be read exits 1" 1 "$STATUS"
assert_out_contains "the repository whose go.mod could not be read is named as failed" "failed: repository ${ID[unreadable-go-mod]}: its go.mod could not be read"
assert_reach "the write token still reaches the repository the plan could read" "requires-kit"
assert_gh_called "the readable repository still gets its bump" "pr create" "mitstack-eu/requires-kit" "--head kit-bump/block-kit-v0.103.1"
assert_names_hidden "a run with an unreadable go.mod"

# --- installations the plan finds nothing in ---------------------------------
rm "$API/installation.json"
INSTALLED=()
release_run --module github.com/mitstack-eu/block-kit --version v0.103.1
check "a run whose installation cannot be listed exits 1" 1 "$STATUS"
assert_out_contains "the run says the installation could not be listed" "the installation's repositories could not be listed"
if [ -z "$REACH" ]; then ok; else bad "a listing that failed hands the write token no repository: got '$REACH'"; fi

install_app_on
release_run --module github.com/mitstack-eu/block-kit --version v0.103.1
check "a run whose installation reaches no repository exits 1" 1 "$STATUS"
assert_out_contains "the run says the installation reaches no repository" "open-kit-bumps: the installation reaches no repository"
if [ -z "$REACH" ]; then ok; else bad "an installation reaching no repository mints no write token: got '$REACH'"; fi
assert_gh_not_called "an installation reaching no repository opens nothing" "pr create"

# --- a plan that owes nothing ---
install_app_on already-past requires-only-healthz no-go-mod-requirement
release_run --module github.com/mitstack-eu/block-kit --version v0.102.0
check "a plan that owes nothing exits 0" 0 "$STATUS"
if [ "$(cat "$ROOT/github-output")" = "repositories=" ]; then ok; else
  bad "a plan that owes nothing hands the write token an empty list"
  indent <"$ROOT/github-output"
fi
assert_gh_not_called "a plan that owes nothing never uses a write token" "fake-write-token"
assert_out_contains "the closing line counts nothing to bump" "open-kit-bumps: block-kit v0.102.0: 3 listed, 0 to bump, 1 up to date, 0 skipped, 0 failed"
assert_names_hidden "a plan that owes nothing"

# --- an installation reaching only archived repositories ---
mkdir -p "$API/second-archived"
printf '{"full_name":"mitstack-eu/second-archived","default_branch":"main","allow_auto_merge":true,"archived":true}\n' >"$API/second-archived/repo.json"
install_app_on archived-block second-archived
release_run --module github.com/mitstack-eu/block-kit --version v0.103.1
check "a run whose installation reaches only archived repositories exits 0" 0 "$STATUS"
assert_out_contains "the run names the first archived repository as skipped" "skipped (archived): repository ${ID[archived-block]}"
assert_out_contains "the run names the second archived repository as skipped" "skipped (archived): repository ${ID[second-archived]}"
assert_out_contains "the closing line counts both as skipped and nothing else" "open-kit-bumps: block-kit v0.103.1: 2 listed, 0 to bump, 0 up to date, 2 skipped, 0 failed"
assert_gh_not_called "an archived repository's go.mod is never read" "contents/go.mod"
if [ -z "$REACH" ]; then ok; else bad "an installation of archived repositories mints no write token: got '$REACH'"; fi
assert_names_hidden "a run over archived repositories"

# --- a listed name of an unexpected shape ---
# The runner reads every printed line as a possible command, so a value is masked only once its shape is known.
printf '{"total_count":2,"repositories":[{"id":4900,"full_name":"mitstack-eu/odd;name","name":"odd;name","default_branch":"main","archived":false},{"id":%d,"full_name":"mitstack-eu/already-past","name":"already-past","default_branch":"main","archived":false}]}\n' "${ID[already-past]}" >"$API/installation.json"
INSTALLED=(already-past)
release_run --module github.com/mitstack-eu/block-kit --version v0.102.0
check "a run listing a name of an unexpected shape exits 1" 1 "$STATUS"
if grep -qF 'odd;name' <<<"$OUT"; then bad "a name of an unexpected shape reaches no output line, a mask command included"; indent <<<"$OUT"; else ok; fi
assert_out_contains "the name of an unexpected shape is named as failed by its id" "failed: repository 4900: the installation listed it with an unexpected name or branch"
assert_names_hidden "a run listing a name of an unexpected shape"

# --- a listed repository whose fields read in the wrong places ---
# An empty default branch shifts the archived flag into the branch, which would read an archived repository as live.
printf '{"total_count":1,"repositories":[{"id":4901,"full_name":"mitstack-eu/archived-block","name":"archived-block","default_branch":"","archived":true}]}\n' >"$API/installation.json"
INSTALLED=(archived-block)
release_run --module github.com/mitstack-eu/block-kit --version v0.102.0
check "a run listing a repository with no default branch exits 1" 1 "$STATUS"
assert_out_contains "the repository with no default branch is named as failed by its id" "failed: repository 4901: the installation listed it in an unexpected shape"
assert_gh_not_called "a repository with no default branch has no go.mod read" "contents/go.mod"

# --- a plan whose repositories output cannot be written ---
install_app_on requires-kit
OUT="$(GITHUB_OUTPUT="$ROOT/no-such-folder/output" GH_TOKEN=fake-read-token bash "$SCRIPT" --plan "$ROOT/plan" --module github.com/mitstack-eu/block-kit --version v0.102.0 2>&1)"
check "a plan whose repositories output cannot be written exits 1" 1 $?
assert_out_contains "the plan says its repositories output could not be written" "open-kit-bumps: the repositories output could not be written"

# --- input refused where it enters ---
refused() { # refused <desc> <argument>... runs the script with the read-only token and wants exit 2
  local desc=$1; shift
  OUT="$(GH_TOKEN=fake-read-token bash "$SCRIPT" "$@" 2>&1)"
  check "$desc" 2 $?
}
refused "a version without its v is refused" --plan "$ROOT/refused" --module github.com/mitstack-eu/block-kit --version 0.102.0
assert_out_contains "the refusal names the version" "0.102.0"
refused "a plan naming no module is refused" --plan "$ROOT/refused" --version v0.102.0
refused "a module path outside the module path shape is refused" --plan "$ROOT/refused" --module 'github.com/mitstack-eu/block-kit;rm' --version v0.102.0
refused "a run naming neither a plan nor a bump is refused" --module github.com/mitstack-eu/block-kit --version v0.102.0
assert_out_contains "the refusal names the first argument as unknown" "unknown argument --module"

install_app_on already-past
release_run --module github.com/mitstack-eu/block-kit --version v0.103.1
OUT="$(GH_TOKEN=fake-write-token bash "$SCRIPT" --bump "$ROOT/plan" 2>&1)"
check "a bump with no read-only token for go is refused" 2 $?
assert_out_contains "the refusal names the missing token" "MODULE_READ_TOKEN"

echo "open-kit-bumps_test: $pass passed, $fail failed"
[ "$fail" -eq 0 ]
