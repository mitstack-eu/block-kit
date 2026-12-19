#!/usr/bin/env bash
# join-coverage.sh joins every coverage profile under a folder, and fails the run when their joined statement
# coverage is below the floor.
#
# Usage: join-coverage.sh <coverage floor in percent> <folder>
#
#   GITHUB_OUTPUT  when set, the joined coverage is appended to it as coverage=<percent>, whether or not it
#                  meets the floor
#
#   exit 0  coverage meets the floor
#   exit 1  coverage is below the floor, or the folder holds no profile
#   exit 2  the arguments are wrong
#
# A statement counts as covered when any profile covers it.
#
# Why this exists. When build-go.sh splits a repository's tests into shards, each shard's profile holds only
# what its share covered, so the floor is judged once on every shard's profiles together.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

main() {
  [ "$#" -eq 2 ] && [ -d "$2" ] || { echo "Usage: join-coverage.sh <coverage floor in percent> <folder>" >&2; exit 2; }
  local floor="$1" profiles=() output=()
  mapfile -t profiles < <(find "$2" -type f -name '*.out' -size +0c | LC_ALL=C sort)
  if [ "${#profiles[@]}" -eq 0 ]; then
    echo "FAIL: $2 holds no coverage profile, so the floor of $floor% cannot be judged"
    exit 1
  fi
  echo "== coverage of ${#profiles[@]} profile(s) joined"
  [ -z "${GITHUB_OUTPUT:-}" ] || output=(-output "$GITHUB_OUTPUT")
  securitygate coverage -floor "$floor" "${output[@]}" "${profiles[@]}" 2>&1
}

main "$@"
