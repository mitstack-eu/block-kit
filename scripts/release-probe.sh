#!/usr/bin/env bash
# release-probe.sh — says whether the registry already holds the version in manifest.yaml, its provenance record and this commit's image.
#
# Usage: REGISTRY=<host> REPOSITORY=<name> scripts/release-probe.sh, in the directory holding manifest.yaml
#
# It reads ghcr.io through crane and any other registry through the AWS CLI.
# Its answers go to $GITHUB_OUTPUT, and a published version's digest to
# $GITHUB_ENV too. It exists so a release never pushes over a version or a
# record it cannot rule out: a read that fails for any reason but an absent
# tag fails the script.
set -euo pipefail

output() {
  echo "$1" >> "$GITHUB_OUTPUT"
}

if [ "${REGISTRY:-}" = ghcr.io ]; then
  # shellcheck source=scripts/template-lib.sh
  . "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"
  crane=$(template_tool crane)
  probe() {
    local answer
    answer=$(tag_digest "$crane" "$REGISTRY/$REPOSITORY:$1") || {
      echo "$answer" >&2
      return 1
    }
    echo "$answer"
  }
  recorded_version() {
    local layer
    layer=$("$crane" manifest "$REGISTRY/$REPOSITORY:$1" | jq -er '.layers[0].digest') || return 1
    "$crane" blob "$REGISTRY/$REPOSITORY@$layer" | jq -er '.payload.blockVersion'
  }
else
  probe() {
    aws ecr batch-get-image --repository-name "$REPOSITORY" --image-ids "imageTag=$1" --query 'images[0].imageId.imageDigest' --output text
  }
fi

VERSION=$(awk '$1=="version:"{print $2; exit}' manifest.yaml)
DIGEST=$(probe "v${VERSION}") || {
  echo "probe for v${VERSION} failed; refusing to guess whether it is published" >&2
  exit 1
}
output "tag=v${VERSION}"
if [ -z "$DIGEST" ] || [ "$DIGEST" = "None" ]; then
  output "published=false"
  output "record=false"
  output "built=true"
  exit 0
fi
echo "already published: v${VERSION} ${DIGEST}"
output "published=true"
output "digest=${DIGEST}"
echo "IMAGE_DIGEST=${DIGEST}" >> "$GITHUB_ENV"

RECORD_TAG="sha256-${DIGEST#sha256:}.prov"
RECORD=$(probe "$RECORD_TAG") || {
  echo "probe for ${RECORD_TAG} failed; refusing to guess whether the provenance record exists" >&2
  exit 1
}
BUILT=$(probe "${GITHUB_SHA}") || {
  echo "probe for ${GITHUB_SHA} failed; refusing to guess whether this commit built v${VERSION}" >&2
  exit 1
}
if [ "$BUILT" = "$DIGEST" ]; then
  output "built=true"
else
  output "built=false"
fi

if [ -n "$RECORD" ] && [ "$RECORD" != "None" ]; then
  # Two versions of one image share the record tag, so on ghcr.io the record may be the other version's.
  if [ "${REGISTRY:-}" = ghcr.io ]; then
    RECORDED=$(recorded_version "$RECORD_TAG") || {
      echo "the record at ${RECORD_TAG} cannot be read; refusing to guess which version it describes" >&2
      exit 1
    }
    if [ "$RECORDED" != "$VERSION" ]; then
      echo "the record at ${RECORD_TAG} describes v${RECORDED}, whose image v${VERSION} shares, so v${VERSION} has no record of its own; release a new version whose image differs" >&2
      exit 1
    fi
  fi
  echo "provenance record present at ${RECORD_TAG}"
  output "record=true"
  exit 0
fi

# The record signs this run's commit, so it is completed only for an image this commit built.
if [ "$BUILT" != "$DIGEST" ]; then
  echo "no provenance record at ${RECORD_TAG}, and v${VERSION} (${DIGEST}) was not built from commit ${GITHUB_SHA} (its sha tag answers ${BUILT:-None}); re-run the failed jobs of the run that published it, while GitHub keeps that run's block-release artifact, to complete the record" >&2
  exit 1
fi
echo "no provenance record at ${RECORD_TAG}; completing it for ${DIGEST}"
output "record=false"
