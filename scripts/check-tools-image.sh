#!/usr/bin/env bash
# check-tools-image.sh checks every file the tools image holds against its pin and runs its programs, as the
# Go template's extra check on block-kit's own image.
#
# Usage: check-tools-image.sh <local image reference>
#
#   exit 0  every file matches its pin and every program runs
#   exit 1  one does not, named by the Go test that failed
#
# Why this exists. The template saves the image for its push only once this check passed.
set -euo pipefail

TOOLS_IMAGE="${1:?usage: check-tools-image.sh <local image reference>}" \
  go test -tags toolsimage -count=1 \
  -run '^TestToolsImage_(HoldsEveryFileAtItsPinInALayerOfItsOwn|CopiesEveryLayerIntoADirectoryItNames|RunsTheSignInCompanion|SignInCompanionKeepsItsKeyOnAFreshVolumeWithEveryCapabilityDropped|RunsTheProbe|RunsTheCertProgram)$' ./helpers/tools
