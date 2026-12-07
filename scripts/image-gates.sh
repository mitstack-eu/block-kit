#!/usr/bin/env bash
# image-gates.sh builds one image of a repository locally, scans it once for vulnerabilities, licences and
# secrets, writes its CycloneDX SBOM, runs the caller's one extra check, and saves the image only when every
# gate passed.
#
# Usage: image-gates.sh <repository> '{"name":..,"dockerfile":..,"context":..[,"platform":..]}' <out dir>
#
#   EXTRA_CHECK  a script in the repository run with the local image reference; non-zero fails the gate
#
#   exit 0  every gate passed, and <out>/<name>.tar and <out>/<name>.cdx.json are written
#   exit 1  a gate failed, each named, and no tarball is written
#   exit 2  the image description cannot be read
#
# Why this exists. The image is pushed by a later job only from the tarball this gate saves, so an image
# that failed a gate never reaches a registry.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

main() {
  [ "$#" -eq 3 ] || { echo "Usage: image-gates.sh <repository> <image json> <out dir>" >&2; exit 2; }
  local repo spec="$2" out="$3" name dockerfile context platform trivy ref status=0
  repo=$(cd "$1" && pwd) || exit 2
  mkdir -p "$out" && out=$(cd "$out" && pwd) || exit 2
  if ! name=$(jq -er '.name | select(test("^[a-z0-9][a-z0-9._-]*$"))' <<<"$spec") \
     || ! dockerfile=$(jq -er '.dockerfile' <<<"$spec") || ! context=$(jq -er '.context' <<<"$spec"); then
    echo "ERROR: $spec names no image with a lowercase name, a dockerfile and a context" >&2
    exit 2
  fi
  platform=$(jq -r '.platform // ""' <<<"$spec")
  ref="block-kit-ci/$name:${GITHUB_SHA:-local}"
  local build=(build --load -f "$repo/$dockerfile" -t "$ref")
  [ -z "$platform" ] || build+=(--platform "$platform")
  if ! docker "${build[@]}" "$repo/$context"; then
    echo "FAIL: $name: the image did not build"
    exit 1
  fi
  trivy=$(template_tool trivy) || exit 1
  local report="$out/$name.trivy.json" sbom="$out/$name.cdx.json" rc=0
  rm -f "$report" "$sbom"
  "$trivy" image --config "" --ignorefile "" --secret-config "" --scanners vuln,license,secret --list-all-pkgs \
    --format json --output "$report" "$ref" || rc=$?
  judge_scan trivy-image "$report" "$out" "$repo" -1 "$rc" || status=1
  [ ! -f "$out/trivy-image.findings.json" ] || mv "$out/trivy-image.findings.json" "$out/$name.trivy-image.findings.json"
  "$trivy" convert --config "" --ignorefile "" --format cyclonedx --output "$sbom" "$report"
  if ! jq -e '.bomFormat == "CycloneDX"' "$sbom" >/dev/null 2>&1; then
    echo "FAIL: $name: the CycloneDX SBOM is empty or unreadable"
    status=1
  fi
  if [ -n "${EXTRA_CHECK:-}" ]; then
    if [[ ! $EXTRA_CHECK =~ ^[A-Za-z0-9._/-]+$ || $EXTRA_CHECK == /* || $EXTRA_CHECK == *..* ]]; then
      echo "FAIL: $name: the extra check $EXTRA_CHECK is no path inside the repository"
      status=1
    elif ! (cd "$repo" && bash "./$EXTRA_CHECK" "$ref"); then
      echo "FAIL: $name: the extra check $EXTRA_CHECK refused the image"
      status=1
    fi
  fi
  if [ "$status" -eq 0 ]; then
    docker save -o "$out/$name.tar" "$ref" || { echo "FAIL: $name: the image could not be saved"; exit 1; }
    echo "ok: $name passed every image gate"
  fi
  exit "$status"
}

main "$@"
