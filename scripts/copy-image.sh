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

fail() {
  echo "FAIL: $*"
  exit 1
}

main() {
  [ "$#" -eq 2 ] || { echo "Usage: copy-image.sh <registry>/<name>@sha256:<digest> <second registry>/<project>/<name>:<tag>" >&2; exit 2; }
  local source="$1" target="$2" crane digest held answer
  if ! [[ $source =~ $BY_DIGEST ]]; then
    echo "FAIL: the image '$source' names no digest, so nothing is copied to $target"
    exit 2
  fi
  digest=${source##*@}
  crane=$(template_tool crane) || exit 1

  held=$(tag_digest "$crane" "$target") || fail "whether $target exists cannot be read: $held"
  if [ -n "$held" ]; then
    [ "$held" = "$digest" ] || fail "$target already names $held, not $digest; moving it is refused"
    echo "ok: $target already names $digest"
    return 0
  fi

  # crane writes the tag after every layer, so a copy that stops part way leaves no tag.
  if ! "$crane" copy "$source" "$target"; then
    if ! answer=$("$crane" digest "$source" 2>&1 >/dev/null); then
      # GitHub's registry gives one answer for an image it does not hold and for one it hides from the run.
      [[ $source != ghcr.io/* ]] || answer+=". If GitHub's registry does hold it, ${GITHUB_REPOSITORY:-this repository} needs Read on the package ${source%@*}"
      fail "copying $source to $target failed, and the source cannot be read: $answer"
    fi
    fail "copying $source to $target failed"
  fi
  held=$("$crane" digest "$target") || fail "the digest $target names after the copy cannot be read"
  [ "$held" = "$digest" ] || fail "$target names $held after the copy, not $digest as $source does"
  echo "ok: $target names $digest, as $source does"
}

main "$@"
