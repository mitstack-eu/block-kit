#!/usr/bin/env bash
# sign-images.sh signs each pushed image digest keyless with the run's OIDC identity, then verifies the
# signature against the template's identity before it passes.
#
# Usage: sign-images.sh '{"<name>": "<registry>/<name>@sha256:<digest>", ...}' <certificate identity>
#
#   exit 0  every digest is signed and its signature verifies as <certificate identity>
#   exit 1  an image is not named by digest, or a signature could not be made or does not verify
#
# Why this exists. A signature that verifies only as the template's own workflow tells a cluster the
# image came from a run that passed every gate.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

readonly ISSUER=https://token.actions.githubusercontent.com

main() {
  [ "$#" -eq 2 ] || { echo "Usage: sign-images.sh <digests json> <certificate identity>" >&2; exit 2; }
  local digests="$1" identity="$2" cosign ref status=0 refs
  local undigested
  if ! undigested=$(jq -r 'to_entries[] | select(.value | type != "string" or (test("@sha256:[0-9a-f]+$") | not))
                           | "\(.key) \(.value)"' <<<"$digests"); then
    echo "FAIL: $digests is no JSON object of image digests, so nothing can be signed"
    exit 1
  fi
  if [ -n "$undigested" ]; then
    echo "FAIL: an image is not named by digest, so none of the list is signed: $undigested"
    exit 1
  fi
  if ! refs=$(jq -er '.[]' <<<"$digests"); then
    echo "FAIL: $digests names no image by digest, so nothing can be signed"
    exit 1
  fi
  cosign=$(template_tool cosign) || exit 1
  while IFS= read -r ref; do
    if ! "$cosign" sign --yes "$ref"; then
      echo "FAIL: signing $ref failed"
      status=1
    elif ! "$cosign" verify --certificate-identity "$identity" --certificate-oidc-issuer "$ISSUER" "$ref" >/dev/null; then
      echo "FAIL: the signature on $ref does not verify as $identity"
      status=1
    else
      echo "ok: $ref is signed and verifies as $identity"
    fi
  done <<<"$refs"
  exit "$status"
}

main "$@"
