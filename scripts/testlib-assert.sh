#!/usr/bin/env bash
# testlib-assert.sh — the pass and fail counters and the exit and output assertions the kit's shell suites share.
#
# Usage: set ASSERT_SEPARATOR when a suite's failure lines put something other than ": " between a case and its reason, then source this file:
#
#   . "$(dirname "${BASH_SOURCE[0]}")/testlib-assert.sh"
#
# It exists so each suite counts and reports its cases the same way, from one copy of these helpers.

pass=0
fail=0
ASSERT_SEPARATOR=${ASSERT_SEPARATOR:-: }

indent() { sed 's/^/    /'; }
ok()  { pass=$((pass + 1)); }
bad() { fail=$((fail + 1)); echo "FAIL: $1"; }

check() { # check <desc> <want-exit> <got-exit>
  if [ "$2" = "$3" ]; then ok; else
    bad "$1 (want exit $2, got $3)"
    [ -n "${OUT:-}" ] && indent <<<"$OUT"
  fi
}

assert_out_contains() { # assert_out_contains <desc> <needle>
  if grep -qF -- "$2" <<<"${OUT:-}"; then ok; else
    bad "$1$ASSERT_SEPARATOR'$2' not in output"
    indent <<<"${OUT:-}"
  fi
}
