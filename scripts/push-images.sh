#!/usr/bin/env bash
# push-images.sh pushes each image tarball the image gates saved to <registry>/<name>:<tag> and prints the
# pushed digests as JSON.
#
# Usage: push-images.sh <images dir> <registry> <github-packages|ecr> <tag>
#
#   The login methods are template-lib.sh's registry_login: github-packages and ecr.
#
#   exit 0  every image is pushed, or its tag already names the same digest; {"<name>": "<ref>@<digest>"}
#           is printed and written to GITHUB_OUTPUT as digests when that is set
#   exit 1  a tag already names another digest, so it is refused and nothing is pushed for it, or a push failed
#   exit 2  the login method is not one the template lists
#
# Why this exists. A tag never moves to new bytes, so what a caller pulled by tag stays what was scanned,
# and no long-lived registry secret is ever stored.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

main() {
  [ "$#" -eq 4 ] || { echo "Usage: push-images.sh <images dir> <registry> <github-packages|ecr> <tag>" >&2; exit 2; }
  local dir="$1" registry="${2%/}" login="$3" tag="$4" crane tar name built existing ref pushed status=0 digests='{}' err
  known_login "$login" || exit 2
  crane=$(template_tool crane) || exit 1
  registry_login "$crane" "$registry" "$login" || exit 1
  err=$(mktemp)
  for tar in "$dir"/*.tar; do
    [ -f "$tar" ] || { echo "FAIL: $dir holds no image tarball, so no image passed its gates"; exit 1; }
    name=$(basename "$tar" .tar)
    ref="$registry/$name:$tag"
    if ! built=$("$crane" digest --tarball "$tar"); then
      echo "FAIL: $name: the tarball's digest cannot be read"
      status=1
      continue
    fi
    if existing=$("$crane" digest "$ref" 2>"$err"); then
      if [ "$existing" != "$built" ]; then
        echo "FAIL: $ref already names $existing, not $built; moving it is refused"
        status=1
        continue
      fi
      echo "ok: $ref already names $built"
    elif ! grep -qE 'MANIFEST_UNKNOWN|NAME_UNKNOWN|404' "$err"; then
      echo "FAIL: $name: whether $ref exists cannot be read: $(cat "$err")"
      status=1
      continue
    elif ! pushed=$("$crane" push "$tar" "$ref") || [ "${pushed##*@}" != "$built" ]; then
      echo "FAIL: $name: pushing $ref failed or pushed another digest (${pushed:-nothing})"
      status=1
      continue
    fi
    digests=$(jq -c --arg n "$name" --arg r "$registry/$name@$built" '. + {($n): $r}' <<<"$digests")
  done
  rm -f "$err"
  printf '%s\n' "$digests"
  [ -z "${GITHUB_OUTPUT:-}" ] || printf 'digests=%s\n' "$digests" >> "$GITHUB_OUTPUT"
  exit "$status"
}

main "$@"
