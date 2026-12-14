#!/usr/bin/env bash
# check-kit-image.sh runs the checks of one of the kit's images, chosen by the image's name, as the Go
# template's extra check on block-kit's own images.
#
# Usage: check-kit-image.sh <local image reference>
#
#   exit 0  the image passed its checks
#   exit 1  it did not, named by the Go test that failed, or the kit builds no image of that name
#
# Why this exists. The template runs one extra check on every image it builds, and saves an image for its
# push only once that check passed.
set -euo pipefail

ref="${1:?usage: check-kit-image.sh <local image reference>}"
name="${ref%:*}"
name="${name##*/}"

case "$name" in
  block-kit-tools)
    TOOLS_IMAGE="$ref" go test -tags toolsimage -count=1 \
      -run '^TestToolsImage_(HoldsEveryFileAtItsPinInALayerOfItsOwn|CopiesEveryLayerIntoADirectoryItNames|RunsTheSignInCompanion|SignInCompanionKeepsItsKeyOnAFreshVolumeWithEveryCapabilityDropped|RunsTheProbe|RunsTheCertProgram)$' ./helpers/tools
    ;;
  egress-guard)
    GUARD_IMAGE="$ref" go -C cmd/egress-guard test -tags guardimage -count=1 -run '^TestGuardImage_' .
    ;;
  *)
    echo "FAIL: the kit builds no image named $name, so check-kit-image.sh has no check for $ref" >&2
    exit 1
    ;;
esac
