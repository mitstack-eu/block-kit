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
#   GITHUB_REPOSITORY, GITHUB_SHA  the run's own, which the certificate on a reused image must name
#
#   exit 0  every image is pushed, or its tag already names the same digest or one signed as <certificate
#           identity> by an earlier run of this repository at this commit, which is reused, with
#           github-packages only where <tag> is GITHUB_SHA; with github-packages a tag naming any other digest
#           is pushed over; {"<name>": "<ref>@<digest>"} is printed and written to GITHUB_OUTPUT as digests
#           when that is set
#   exit 1  a tarball differs from its reported digest, has none, or is missing for one, so no image is pushed
#           at all; or with ecr a tag already names another digest no such run signed, so nothing is pushed for
#           it; or a push, a read of the registry or the PRIVATE_IMAGES check failed
#   exit 2  the login method is not one the template lists
#
# Why this exists. An image reaches a registry only as the bytes that were scanned, and no long-lived registry
# secret is ever stored. A re-run builds the same commit to other bytes, so it reuses the digest the earlier
# run's gates passed and signed, and never an image somebody else put under the commit's tag.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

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
    fi
    # Every caller of the template shares its identity, and cosign skips a flag whose value is empty.
    if [ "$existing" = "$built" ]; then
      echo "ok: $ref already names $built"
    # The certificate names the commit the workflow ran at, which proves nothing about an image built from another one.
    elif [ -n "$existing" ] && { [ "$login" = ecr ] || [ "$tag" = "${GITHUB_SHA:?}" ]; } && signed_as "$cosign" "$identity" "$registry/$name@$existing" \
      --certificate-github-workflow-repository "${GITHUB_REPOSITORY:?}" --certificate-github-workflow-sha "${GITHUB_SHA:?}"; then
      echo "ok: $ref already names $existing, which an earlier run of this commit pushed and signed, so it is reused"
      built=$existing
    elif [ -n "$existing" ] && [ "$login" = ecr ]; then
      echo "FAIL: $ref already names $existing, which is not shown to be signed by a run of $GITHUB_REPOSITORY at $GITHUB_SHA, and a tag on ECR cannot be replaced, so nothing is pushed; build another commit to release"
      status=1
      continue
    else
      [ -z "$existing" ] || echo "$ref names $existing, which is not shown to be built from $tag and signed by a run of $GITHUB_REPOSITORY at that commit, so this run's own image replaces it"
      if ! pushed=$("$crane" push "$tar" "$ref") || [ "${pushed##*@}" != "$built" ]; then
        echo "FAIL: $name: pushing $ref failed or pushed another digest (${pushed:-nothing})"
        status=1
        continue
      fi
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
