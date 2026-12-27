#!/usr/bin/env bash
# tag-image.sh adds a release tag to one digest the Go template pushed, once its signature verifies as the
# template's, and hands on the tagged reference.
#
# Usage: tag-image.sh <digests json> <image name> <tag> <certificate identity> <github-packages|ecr>
#
#   exit 0  the digest is tagged, and ref=<registry>/<name>:<tag>@<digest> is written to GITHUB_OUTPUT when set
#   exit 1  the template pushed no such image, its signature does not verify, the tag names another digest on
#           GitHub's registry or cannot be read there, or a tool fetch, the login or the tagging failed, so
#           nothing is tagged
#   exit 2  the login method is not one the template lists
#
# Why this exists. A release names only bytes that passed the template's gates and carry its signature.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

main() {
  [ "$#" -eq 5 ] || { echo "Usage: tag-image.sh <digests json> <image name> <tag> <certificate identity> <login>" >&2; exit 2; }
  local digests="$1" name="$2" tag="$3" identity="$4" login="$5" ref cosign crane
  known_login "$login" || exit 2
  if ! ref=$(jq -er --arg n "$name" '.[$n] | select(type == "string" and test("@sha256:[0-9a-f]+$"))' <<<"$digests"); then
    echo "FAIL: the template pushed no image named $name, so there is nothing to tag"
    exit 1
  fi
  cosign=$(template_tool cosign) || exit 1
  crane=$(template_tool crane) || exit 1
  registry_login "$crane" "$ref" "$login" || exit 1
  if ! signed_as "$cosign" "$identity" "$ref"; then
    echo "FAIL: the signature on $ref does not verify as $identity, so it is not tagged"
    exit 1
  fi
  if [ "$login" = github-packages ]; then
    tag_unmoved "$crane" "${ref%@*}:$tag" "${ref##*@}" || exit 1
  fi
  if ! "$crane" tag "$ref" "$tag"; then
    echo "FAIL: tagging $ref as $tag failed"
    exit 1
  fi
  local tagged="${ref%@*}:$tag@${ref##*@}"
  echo "ok: $tagged"
  [ -z "${GITHUB_OUTPUT:-}" ] || printf 'ref=%s\n' "$tagged" >> "$GITHUB_OUTPUT"
}

main "$@"
