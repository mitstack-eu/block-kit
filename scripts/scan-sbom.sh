#!/usr/bin/env bash
# scan-sbom.sh scans a stored CycloneDX SBOM with the pinned Trivy and judges it by the image gate's stop rule.
#
# Usage: scan-sbom.sh <sbom file> <out dir>
#
#   exit 0  no fixable vulnerability, forbidden licence or secret
#   exit 1  one is found, each named
#   exit 2  Trivy wrote no report
#
# Why this exists. An image already running is scanned again from the SBOM its push stored, with no pull.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

main() {
  [ "$#" -eq 2 ] || { echo "Usage: scan-sbom.sh <sbom file> <out dir>" >&2; exit 2; }
  local sbom="$1" out="$2" trivy rc=0
  mkdir -p "$out" && out=$(cd "$out" && pwd) || exit 2
  trivy=$(template_tool trivy) || exit 2
  rm -f "$out/trivy-sbom.json"
  "$trivy" sbom --scanners vuln,license --format json --output "$out/trivy-sbom.json" "$sbom" || rc=$?
  judge_scan trivy-sbom "$out/trivy-sbom.json" "$out" "$PWD" -1 "$rc"
}

main "$@"
