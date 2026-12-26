#!/usr/bin/env bash
# build-go.sh builds, vets, lints and tests every Go module of a repository, and holds their joined statement
# coverage to a floor.
#
# Usage: build-go.sh <repository> <coverage floor in percent> <out dir>
#
#   RACE           true runs the tests with Go's race detector
#   SHARDS         above 1, splits each module's tests across that many runs, each on its own runner
#   SHARD          the run this one is, from 1 to SHARDS: it tests its share of each module's test names, sorted
#                  and dealt out in turn, and leaves the floor to join-coverage.sh; only the first builds, vets
#                  and lints
#   GITHUB_OUTPUT  when set and SHARDS is 1, the joined coverage is appended to it as coverage=<percent>,
#                  whether or not it meets the floor
#
#   exit 0  every step this run takes passed and, when SHARDS is 1, coverage meets the floor
#   exit 1  a step failed, each named, or coverage is below the floor
#   exit 2  the arguments, SHARD or SHARDS are wrong
#
# A module under a testdata or vendor directory is left out, and so is one holding no package, such as a
# module that only pins tools. Each module's coverage profile is written to <out>/coverage-<n>.out, and a
# shard holding none of a module's tests still writes one, listing every statement. A shard also writes
# <out>/reaches-<SHARD>.json, the spec.reaches entries its tests left unreached in each package that calls
# kittest.RunRecordingEgress, for join-reaches.sh to judge, and fails a module that names it from a kit too
# old to report them.
#
# Why this exists. A repository with several modules is gated whole, with the kit's golangci-lint
# configuration rather than any the repository carries.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

readonly KITTEST=github.com/mitstack-eu/block-kit/verify/kittest
# A kit whose kittest reads this setting writes the reports.
readonly REPORT_SETTING=KITTEST_REACHES_REPORT_DIR

step() {
  local module="$1" what="$2"
  shift 2
  if ! "$@"; then
    echo "FAIL: $module: $what failed"
    return 1
  fi
}

# callers_unable_to_report prints each file that names RunRecordingEgress among those the module's test binaries
# are built from, helpers of another module included, when the kit they are built with writes no report.
callers_unable_to_report() {
  local dir="$1" files kit=() others=()
  shift
  # shellcheck disable=SC2016 # go list expands its own variables
  files=$(go -C "$dir" list -deps -test "$@" -f '{{if not .Standard}}{{$p := .}}{{range .GoFiles}}{{$p.ImportPath}}{{"\t"}}{{$p.Dir}}/{{.}}{{"\n"}}{{end}}{{end}}' ./...) || return 1
  mapfile -t kit < <(awk -F '\t' -v kit="$KITTEST" '$1 == kit { print $2 }' <<<"$files")
  [ "${#kit[@]}" -gt 0 ] || return 0
  ! grep -q "$REPORT_SETTING" "${kit[@]}" || return 0
  # Go generates the main file of each package whose import path ends in .test, so it is no file to search.
  mapfile -t others < <(awk -F '\t' -v kit="$KITTEST" '$1 != kit && $1 !~ /\.test$/ { print $2 }' <<<"$files" | LC_ALL=C sort -u)
  grep -l RunRecordingEgress "${others[@]}" < /dev/null || [ "$?" -eq 1 ]
}

# require_reports fails a module whose tests passed and wrote no report because its kit cannot write one, since
# nothing would then judge an entry no shard reached.
require_reports() {
  local module="$1" dir="$2" reports="$3" callers
  shift 3
  [ -z "$(find "$reports" -name '*.json' -print -quit)" ] || return 0
  callers=$(callers_unable_to_report "$dir" "$@") || { echo "FAIL: $module: the files its tests are built from could not be read"; return 1; }
  [ -n "$callers" ] || return 0
  echo "FAIL: $module: these files name kittest.RunRecordingEgress, from a block-kit release too old to report the spec.reaches entries a shard reached; raise block-kit in the module's go.mod to the release the workflow's uses: line names:"
  printf '%s\n' "$callers"
  return 1
}

# collect_reports joins the reports under <folder>/<module number>/ into <file>, naming the module by its number,
# since two modules of one repository may share a path.
collect_reports() {
  local shard="$1" folder="$2" file="$3" reports=()
  mapfile -t reports < <(find "$folder" -name '*.json' | LC_ALL=C sort)
  jq -n --argjson shard "$shard" \
    '{shard: $shard, reports: [inputs | . + {module:(input_filename | split("/")[-2])}]}' "${reports[@]}" < /dev/null > "$file"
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
  local profiles=() race=() run=() reporting=() reaches="$out/reaches"
  rm -rf "$reaches"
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
      mkdir -p "$reaches/$n" || exit 1
      reporting=(env "$REPORT_SETTING=$reaches/$n")
    fi
    if ! step "$module" "go test" "${reporting[@]}" go -C "$dir" "${test[@]}" "${run[@]}" -coverprofile="$out/coverage-$n.out" ./...; then
      status=1
    elif [ "$shards" -gt 1 ]; then
      require_reports "$module" "$dir" "$reaches/$n" "${race[@]}" || status=1
    fi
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
    collect_reports "$shard" "$reaches" "$out/reaches-$shard.json" || { echo "FAIL: the reports of unreached spec.reaches entries could not be joined"; status=1; }
    echo "== spec.reaches: shard $shard of $shards leaves each entry its tests did not reach to join-reaches.sh, which judges every shard joined"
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
