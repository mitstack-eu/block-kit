#!/usr/bin/env bash
# release-registry.sh — refuses a ghcr-repository input a release cannot go to.
#
# Usage: ECR_REPOSITORY=<ecr-repository> GHCR_REPOSITORY=<ghcr-repository> scripts/release-registry.sh
#
# A run's token writes only the packages of its own repository's owner, and a
# release goes to one registry. This stops a call asking for anything else
# before any job pushes, with a message naming the input to correct.
set -euo pipefail

ECR_REPOSITORY="${ECR_REPOSITORY:-}" GHCR_REPOSITORY="${GHCR_REPOSITORY:-}"

refuse() {
  echo "::error::$1, so nothing is published" >&2
  exit 1
}

owner=${GITHUB_REPOSITORY_OWNER,,}
if [ -n "$ECR_REPOSITORY" ]; then
  refuse "the inputs ecr-repository and ghcr-repository are both set, and a release goes to one registry; name one of them"
fi
if [[ ! $GHCR_REPOSITORY =~ ^[a-z0-9._-]+/[a-z0-9._-]+$ ]]; then
  refuse "the input ghcr-repository '$GHCR_REPOSITORY' is not <owner>/<name> in lower case"
fi
if [ "${GHCR_REPOSITORY%%/*}" != "$owner" ]; then
  refuse "the input ghcr-repository '$GHCR_REPOSITORY' is not a package of this repository's owner $owner"
fi
