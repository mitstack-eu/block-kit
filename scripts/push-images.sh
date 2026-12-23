#!/usr/bin/env bash
# push-images.sh compares each image tarball the image gates saved with the digest they reported for it, pushes
# each to <registry>/<name>:<tag> once every one matches, and prints the pushed digests as JSON.
#
# Usage: push-images.sh <images dir> <registry> <github-packages|ecr> <tag> <certificate identity>
#
#   The login methods are template-lib.sh's registry_login: github-packages and ecr.
#
#   STORED_DIGESTS  the image job's stored-digests output, as {"<name>": {"image": "sha256:.."}}, whose image
#                   digests must match the tarballs one for one; an empty one refuses them all
#   PRIVATE_IMAGES  true pushes nothing to a package an anonymous reader can read, and fails an image one can
#                   read once it is pushed; an anonymous read that fails for any reason other than the
#                   registry's refusal fails the image too
#
#   exit 0  every image is pushed, or its tag already names the same digest or one signed as <certificate
#           identity> by an earlier run of the same commit, which is reused; {"<name>": "<ref>@<digest>"}
#           is printed and written to GITHUB_OUTPUT as digests when that is set
#   exit 1  a tarball differs from its reported digest, has none, or is missing for one, so no image is pushed
#           at all; or a tag already names another digest the template did not sign, so it is refused and
#           nothing is pushed for it; or a push, a read of the registry or the PRIVATE_IMAGES check failed
#   exit 2  the login method is not one the template lists
#
# Why this exists. A tag never moves to new bytes, so what a caller pulled by tag stays what was scanned,
# and no long-lived registry secret is ever stored. A re-run builds the same commit to other bytes, so it
# reuses the digest the earlier run's gates passed and signed rather than fail.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

# refused_to_anonymous reads a package's tags (ls) before a push, or the pushed image (manifest), with no credential.
refused_to_anonymous() {
  local crane="$1" verb="$2" ref="$3" anon answer refusal='UNAUTHORIZED|DENIED|status code (401|403)\b'
  # Only before the push can the package be missing.
  [ "$verb" != ls ] || refusal+='|NAME_UNKNOWN|status code 404\b'
  anon=$(mktemp -d) || return 1
  if answer=$(DOCKER_CONFIG="$anon" "$crane" "$verb" "$ref" 2>&1 >/dev/null); then
    rm -rf "$anon"
    echo "FAIL: $ref reads as public to an anonymous reader, and private-images asks that it does not"
    return 1
  fi
  rm -rf "$anon"
  # A network error names the address it could not reach, and a package may be called app-404.
  if grep -qE "$refusal" <<<"$answer"; then
    echo "ok: $ref is refused to an anonymous reader"
    return 0
  fi
  echo "FAIL: whether $ref reads as public cannot be read: $answer"
  return 1
}

main() {
  [ "$#" -eq 5 ] || { echo "Usage: push-images.sh <images dir> <registry> <github-packages|ecr> <tag> <certificate identity>" >&2; exit 2; }
  local dir="$1" registry="${2%/}" login="$3" tag="$4" identity="$5" crane cosign tar name built existing ref pushed status=0 digests='{}'
  known_login "$login" || exit 2
  if ! compare_stored "${STORED_DIGESTS:-}" image "$dir" .tar; then
    echo "FAIL: a stored image is not the one the image gates passed, so no image is pushed"
    exit 1
  fi
  crane=$(template_tool crane) || exit 1
  cosign=$(template_tool cosign) || exit 1
  registry_login "$crane" "$registry" "$login" || exit 1
  for tar in "$dir"/*.tar; do
    [ -f "$tar" ] || { echo "FAIL: $dir holds no image tarball, so no image passed its gates"; exit 1; }
    name=$(basename "$tar" .tar)
    ref="$registry/$name:$tag"
    if ! built=$("$crane" digest --tarball "$tar"); then
      echo "FAIL: $name: the tarball's digest cannot be read"
      status=1
      continue
    fi
    if [ "${PRIVATE_IMAGES:-false}" = true ] && ! refused_to_anonymous "$crane" ls "$registry/$name"; then
      status=1
      continue
    fi
    if ! existing=$(tag_digest "$crane" "$ref"); then
      echo "FAIL: $name: whether $ref exists cannot be read: $existing"
      status=1
      continue
    elif [ -n "$existing" ]; then
      if [ "$existing" != "$built" ] && signed_as "$cosign" "$identity" "$registry/$name@$existing"; then
        echo "ok: $ref already names $existing, which an earlier run of this commit pushed and signed, so it is reused"
        built=$existing
      elif [ "$existing" != "$built" ]; then
        echo "FAIL: $ref already names $existing, not $built, and it carries no signature as $identity; moving it is refused"
        status=1
        continue
      else
        echo "ok: $ref already names $built"
      fi
    elif ! pushed=$("$crane" push "$tar" "$ref") || [ "${pushed##*@}" != "$built" ]; then
      echo "FAIL: $name: pushing $ref failed or pushed another digest (${pushed:-nothing})"
      status=1
      continue
    fi
    if [ "${PRIVATE_IMAGES:-false}" = true ] && ! refused_to_anonymous "$crane" manifest "$registry/$name@$built"; then
      status=1
      continue
    fi
    digests=$(jq -c --arg n "$name" --arg r "$registry/$name@$built" '. + {($n): $r}' <<<"$digests")
  done
  printf '%s\n' "$digests"
  [ -z "${GITHUB_OUTPUT:-}" ] || printf 'digests=%s\n' "$digests" >> "$GITHUB_OUTPUT"
  exit "$status"
}

main "$@"
