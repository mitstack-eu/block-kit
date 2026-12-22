#!/usr/bin/env bash
# copy-image.sh copies one image, named by its digest, to a tag in a second registry, and passes only when that
# registry reports the same digest at the tag.
#
# Usage: copy-image.sh <registry>/<name>@sha256:<digest> <second registry>/<project>/<name>:<tag>
#
#   The run is already logged in to both registries, since crane reads the logins Docker keeps.
#
#   exit 0  the tag names the digest in the second registry, copied now or found there from an earlier run
#   exit 1  the tag already names another digest and is not moved, or a tool fetch, a read of the second
#           registry or the copy failed, or that registry reports another digest after the copy
#   exit 2  the arguments are not two, or the first names no digest
#
# Why this exists. A release two registries hold is one release only while both name one digest, so a run stops
# here, before anything records the release, when they do not.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

readonly BY_DIGEST='^[^@[:space:]]+@sha256:[0-9a-f]{64}$'
# Registries word a missing tag or repository differently, and Harbor's NOT_FOUND is no code of the OCI specification.
readonly ABSENT='MANIFEST_UNKNOWN|NAME_UNKNOWN|NOT_FOUND|status code 404\b'

fail() {
  echo "FAIL: $*"
  exit 1
}

main() {
  [ "$#" -eq 2 ] || { echo "Usage: copy-image.sh <registry>/<name>@sha256:<digest> <second registry>/<project>/<name>:<tag>" >&2; exit 2; }
  local source="$1" target="$2" crane digest held
  if ! [[ $source =~ $BY_DIGEST ]]; then
    echo "FAIL: the image '$source' names no digest, so nothing is copied to $target"
    exit 2
  fi
  digest=${source##*@}
  crane=$(template_tool crane) || exit 1
  err=$(mktemp) || exit 1
  trap 'rm -f "$err"' EXIT

  if held=$("$crane" digest "$target" 2>"$err"); then
    [ "$held" = "$digest" ] || fail "$target already names $held, not $digest; moving it is refused"
    echo "ok: $target already names $digest"
    return 0
  fi
  grep -qE "$ABSENT" "$err" || fail "whether $target exists cannot be read: $(cat "$err")"

  # crane writes the tag after every layer, so a copy that stops part way leaves no tag.
  "$crane" copy "$source" "$target" || fail "copying $source to $target failed"
  held=$("$crane" digest "$target" 2>"$err") || fail "the digest $target names after the copy cannot be read: $(cat "$err")"
  [ "$held" = "$digest" ] || fail "$target names $held after the copy, not $digest as $source does"
  echo "ok: $target names $digest, as $source does"
}

main "$@"
