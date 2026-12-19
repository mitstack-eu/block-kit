#!/usr/bin/env bash
# build-go.sh builds, vets, lints and tests every Go module of a repository, and fails the run when their
# joined statement coverage is below the floor.
#
# Usage: build-go.sh <repository> <coverage floor in percent> <out dir>
#
#   RACE           true runs the tests with Go's race detector
#   SHARDS         above 1, splits each module's tests across that many runs, each on its own runner
#   SHARD          the run this one is, from 1 to SHARDS: it tests its share of each module's test names, sorted
#                  and dealt out in turn, and leaves the floor to join-coverage.sh; only the first builds, vets
#                  and lints
#   GITHUB_OUTPUT  when set, the joined coverage is appended to it as coverage=<percent>, whether or not it
#                  meets the floor
#
#   exit 0  every module built, vetted, linted and tested, and coverage meets the floor
#   exit 1  a step failed, each named, or coverage is below the floor
#   exit 2  the arguments, SHARD or SHARDS are wrong
#
# A module under a testdata or vendor directory is left out, and so is one holding no package, such as a
# module that only pins tools. Each module's coverage profile is written to <out>/coverage-<n>.out, and a
# shard holding none of a module's tests still writes one, of every statement uncovered.
#
# Why this exists. A repository with several modules is gated whole, with the kit's golangci-lint
# configuration rather than any the repository carries.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

step() {
  local module="$1" what="$2"
  shift 2
  if ! "$@"; then
    echo "FAIL: $module: $what failed"
    return 1
  fi
}

main() {
  [ "$#" -eq 3 ] || { echo "Usage: build-go.sh <repository> <coverage floor in percent> <out dir>" >&2; exit 2; }
  local repo floor="$2" out="$3" lint status=0 n=0 dir module packages names share
  local shards="${SHARDS:-1}" shard="${SHARD:-}"
  [ "$shards" != 1 ] || shard=${shard:-1}
  if ! [[ "$shards" =~ ^[1-9][0-9]*$ && "$shard" =~ ^[1-9][0-9]*$ ]] || [ "$shard" -gt "$shards" ]; then
    echo "build-go.sh: SHARD must be a whole number from 1 to SHARDS, and SHARDS one from 1; got SHARD='${SHARD:-}' SHARDS='${SHARDS:-}'" >&2
    exit 2
  fi
  repo=$(cd "$1" && pwd) || exit 2
  mkdir -p "$out" && out=$(cd "$out" && pwd) || exit 2
  if [ "$shard" -eq 1 ] && ! lint=$(template_tool golangci-lint); then
    echo "FAIL: golangci-lint could not be fetched at its pin"
    exit 1
  fi
  local profiles=() race=() run=()
  [ "${RACE:-false}" != true ] || race=(-race)
  local test=(test -count=1 -covermode=atomic "${race[@]}")
  while IFS= read -r dir; do
    n=$((n + 1))
    dir="$repo/$dir"
    module=$(go -C "$dir" list -m) || { echo "FAIL: $dir: go list -m failed"; status=1; continue; }
    echo "== $module"
    packages=$(go -C "$dir" list -e ./...) || { echo "FAIL: $module: go list failed"; status=1; continue; }
    if [ -z "$packages" ]; then
      echo "$module holds no package, so there is nothing to build or test"
      continue
    fi
    if [ "$shard" -eq 1 ]; then
      step "$module" "go build" go -C "$dir" build ./... || status=1
      step "$module" "go vet" go -C "$dir" vet ./... || status=1
      # shellcheck disable=SC2016 # the inner shell expands its own arguments
      step "$module" "golangci-lint" bash -c 'cd "$1" && "$2" run --config "$3" ./...' lint "$dir" "$lint" "$TEMPLATE_KIT/security/golangci.yml" || status=1
    fi
    run=()
    if [ "$shards" -gt 1 ]; then
      if ! names=$(go -C "$dir" test "${race[@]}" -list . ./... 2>&1); then
        printf '%s\n' "$names"
        echo "FAIL: $module: go test -list failed"
        status=1
        continue
      fi
      share=$(grep -E '^(Test|Fuzz|Example)' <<<"$names" | LC_ALL=C sort -u | awk -v n="$shards" -v k="$shard" '(NR - 1) % n == k - 1')
      if [ -z "$share" ]; then
        echo "shard $shard of $shards holds none of $module's tests, so it runs none"
        run=(-run '^$')
      else
        echo "shard $shard of $shards runs $(wc -l <<<"$share") of $module's tests"
        run=(-run "^($(paste -sd '|' - <<<"$share"))\$")
      fi
    fi
    step "$module" "go test" go -C "$dir" "${test[@]}" "${run[@]}" -coverprofile="$out/coverage-$n.out" ./... || status=1
    [ ! -s "$out/coverage-$n.out" ] || profiles+=("$out/coverage-$n.out")
  done < <(git -C "$repo" ls-files | grep -E '(^|/)go\.mod$' | grep -Ev '(^|/)(testdata|vendor)/' | xargs -r -n1 dirname)
  if [ "$n" -eq 0 ]; then
    echo "FAIL: $repo holds no Go module, so there is nothing to build"
    exit 1
  fi
  if [ "${#profiles[@]}" -eq 0 ]; then
    echo "FAIL: no module wrote a coverage profile, so the floor of $floor% cannot be judged"
    exit 1
  fi
  if [ "$shards" -gt 1 ]; then
    echo "== coverage: shard $shard of $shards leaves the floor of $floor% to join-coverage.sh, which judges every shard's profiles joined"
    exit "$status"
  fi
  echo "== coverage"
  local output=()
  [ -z "${GITHUB_OUTPUT:-}" ] || output=(-output "$GITHUB_OUTPUT")
  securitygate coverage -floor "$floor" "${output[@]}" "${profiles[@]}" 2>&1 || status=1
  exit "$status"
}

main "$@"
