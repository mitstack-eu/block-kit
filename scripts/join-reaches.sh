#!/usr/bin/env bash
# join-reaches.sh joins what every shard's tests reached, and fails the run on each spec.reaches entry of a
# package that no shard's tests reached.
#
# Usage: SHARDS=<count> join-reaches.sh <folder>
#
#   SHARDS  the number of shards build-go.sh split the tests into, each of which wrote reaches-<shard>.json
#
#   exit 0  every entry was reached by some shard, or a shard says why its package cannot be judged
#   exit 1  no shard reached an entry, a shard handed over no report of a package another reports, the folder
#           holds no report, or a report cannot be read
#   exit 2  the arguments or SHARDS are wrong
#
# A package that no shard reports is not judged: it never calls kittest.RunRecordingEgress, or every shard's run
# of it ended before the report, which fails the build job.
#
# Why this exists. When build-go.sh splits a repository's tests into shards, a shard cannot tell an entry no
# test calls from one another shard's test calls, so the entries are judged once on every shard together.
set -uo pipefail

# shellcheck disable=SC2016 # jq expands its own variables
readonly JOIN='
  [inputs | .shard as $shard | .reports[] | . + {shard: $shard}]
  | group_by([.module, .package])
  | map(
      . as $runs
      | ([range(1; $shards + 1)] - map(.shard)) as $silent
      | "== spec.reaches of \(.[0].package), judged on \($shards) shards joined" as $title
      | if ($silent | length) > 0 then
          {fails: true, lines: [$title, "FAIL: shard \($silent | map(tostring) | join(", ")) handed over no report of the spec.reaches entries its tests reached, so none can be judged"]}
        elif any(.unjudged) then
          {fails: false, lines: [$title, "not judged: " + (map(select(.unjudged) | "in shard \(.shard) \(.unjudged)") | join(", "))]}
        else
          reduce $runs[1:][] as $run ($runs[0].unreached; . - (. - $run.unreached))
          | if length > 0 then {fails: true, lines: ([$title] + .)} else {fails: false, lines: [$title, "every entry was reached"]} end
        end)'

main() {
  [ "$#" -eq 1 ] && [ -d "$1" ] || { echo "Usage: SHARDS=<count> join-reaches.sh <folder>" >&2; exit 2; }
  if ! [[ "${SHARDS:-}" =~ ^[1-9][0-9]*$ ]]; then
    echo "join-reaches.sh: SHARDS must be a whole number from 1; got '${SHARDS:-}'" >&2
    exit 2
  fi
  local files=() verdict
  mapfile -t files < <(find "$1" -type f -name 'reaches-*.json' | LC_ALL=C sort)
  if [ "${#files[@]}" -eq 0 ]; then
    echo "FAIL: $1 holds no shard's report of the spec.reaches entries its tests reached, so none can be judged"
    exit 1
  fi
  if ! verdict=$(jq -n --argjson shards "$SHARDS" "$JOIN" "${files[@]}"); then
    echo "FAIL: the shards' reports of the spec.reaches entries their tests reached cannot be read"
    exit 1
  fi
  jq -r 'if length > 0 then .[].lines[] else "no shard reported a package that calls kittest.RunRecordingEgress, so no spec.reaches entry is judged" end' <<<"$verdict"
  jq -e 'any(.[]; .fails) | not' <<<"$verdict" > /dev/null
}

main "$@"
