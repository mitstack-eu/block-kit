#!/usr/bin/env bash
# credential-runner.sh — passes the runner publish-block.yml's credential jobs would take only when GitHub hosts it or the organisation accepted it.
#
# Usage: REQUESTED=<credential-runs-on> ACCEPTED=<CREDENTIAL_RUNS_ON> scripts/credential-runner.sh
#
# The jobs that hold a credential run on REQUESTED, else on ACCEPTED. This
# passes a single ubuntu label GitHub hosts, or ACCEPTED's own value compared
# as JSON, and fails naming the value otherwise, so a call aimed at a runner
# shared with other repositories stops before any credential is handed out.
set -euo pipefail

REQUESTED="${REQUESTED:-}" ACCEPTED="${ACCEPTED:-}"
printable() { printf '%s' "$1" | tr -d '\r\n'; }
runner="${REQUESTED:-$ACCEPTED}"
from="credential-runs-on"
[ -n "$REQUESTED" ] || from="the CREDENTIAL_RUNS_ON variable"

if [ -z "$runner" ]; then
  echo "::error::no runner for the jobs holding a credential: pass credential-runs-on, or set the organisation's CREDENTIAL_RUNS_ON variable to a JSON list of runner labels"
  exit 1
fi
if ! jq -se 'length == 1' >/dev/null 2>&1 <<<"$runner"; then
  echo "::error::$from $(printable "$runner") is no JSON value; pass a list of runner labels such as [\"ubuntu-latest\"]"
  exit 1
fi
# A value no job can run on, such as null or [], would otherwise pass by equalling the variable it came from.
if ! jq -e 'def is_label: type == "string" and test("\\A\\S+\\z");
    def is_labels: is_label or (type == "array" and length > 0 and all(.[]; is_label));
    is_labels or (type == "object" and length > 0 and all(to_entries[]; (.key == "group" and (.value | is_label)) or (.key == "labels" and (.value | is_labels))))' >/dev/null <<<"$runner"; then
  echo "::error::$from $(printable "$runner") is no runner: pass a list of runner labels such as [\"ubuntu-latest\"], or a runner group"
  exit 1
fi
if [ -n "$ACCEPTED" ] && jq -ne --argjson accepted "$ACCEPTED" --argjson runner "$runner" '$accepted == $runner' >/dev/null 2>&1; then
  echo "the jobs holding a credential run on $(printable "$runner"), the CREDENTIAL_RUNS_ON variable's value"
  exit 0
fi
if jq -e '(if type == "array" and length == 1 then .[0] else . end) | type == "string" and test("\\Aubuntu-(latest|[0-9]{2}\\.[0-9]{2})\\z")' >/dev/null <<<"$runner"; then
  echo "the jobs holding a credential run on $(printable "$runner"), a runner GitHub hosts"
  exit 0
fi
echo "::error::$from $(printable "$runner") is neither a runner GitHub hosts nor the CREDENTIAL_RUNS_ON variable's value $(printable "${ACCEPTED:-(unset)}")"
exit 1
