#!/usr/bin/env bash
# scan-govulncheck.sh runs the pinned govulncheck over every Go module of a repository and judges each
# report by the security standard's stop rule.
#
# Usage: scan-govulncheck.sh <repository> <out dir>
#
#   GOVULNCHECK_DB             the vulnerability database govulncheck reads, such as the run's daily copy
#   REFUSE_FIXABLE_EXCEPTIONS  true refuses an exception for a vulnerability that has a fixed version
#
#   exit 0  no module calls a vulnerable function
#   exit 1  one does, naming the advisory and the module at its version
#   exit 2  govulncheck wrote no report for a module or exited with an error, or the repository holds no Go
#           package
#
# Why this exists. Every module is scanned, a nested one included and a fixture under testdata or vendor
# left out, so none is missed by a list someone forgot to extend. A module holding no package, such as one
# that only pins tools, has no code to call anything; osv-scanner still reads what it requires.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

main() {
  [ "$#" -eq 2 ] || { echo "Usage: scan-govulncheck.sh <repository> <out dir>" >&2; exit 2; }
  local repo out="$2" bin dir n=0 status=0 rc packages
  repo=$(cd "$1" && pwd) || exit 2
  mkdir -p "$out/govulncheck" && out=$(cd "$out" && pwd) || exit 2
  bin=$(template_tool govulncheck) || exit 2
  local db=()
  [ -z "${GOVULNCHECK_DB:-}" ] || db=(-db "$GOVULNCHECK_DB")
  local reports="$out/govulncheck"
  while IFS= read -r dir; do
    n=$((n + 1))
    if ! packages=$(go -C "$repo/$dir" list -e ./...); then
      echo "ERROR: go list failed for $dir, so which packages govulncheck must read is unknown"
      exit 2
    fi
    if [ -z "$packages" ]; then
      echo "$dir holds no package, so govulncheck has no call to trace there"
      continue
    fi
    rc=0
    (cd "$repo/$dir" && "$bin" -json "${db[@]}" ./...) > "$reports/$n.json" || rc=$?
    if [ ! -s "$reports/$n.json" ]; then
      echo "ERROR: govulncheck wrote no report for $dir (exit $rc)"
      exit 2
    fi
    # In -json mode govulncheck exits 0 whatever it finds, so any other status is an error.
    if [ "$rc" -ne 0 ]; then
      echo "ERROR: govulncheck exited $rc for $dir, so its report cannot be read as complete"
      exit 2
    fi
  done < <(git -C "$repo" ls-files | grep -E '(^|/)go\.mod$' | grep -Ev '(^|/)(testdata|vendor)/' | xargs -r -n1 dirname)
  if [ "$n" -eq 0 ]; then
    echo "ERROR: $repo holds no Go module for govulncheck to scan"
    exit 2
  fi
  if ! compgen -G "$reports/*.json" >/dev/null; then
    echo "ERROR: no Go module of $repo holds a package for govulncheck to scan"
    exit 2
  fi
  cat "$reports"/*.json > "$out/govulncheck.json"
  judge_scan govulncheck "$out/govulncheck.json" "$out" "$repo" || status=$?
  exit "$status"
}

main "$@"
