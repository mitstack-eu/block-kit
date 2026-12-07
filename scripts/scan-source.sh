#!/usr/bin/env bash
# scan-source.sh runs one source scanner of the Go CI template over a repository with the kit's own config,
# and judges its report by the security standard's stop rule.
#
# Usage: scan-source.sh <gitleaks|osv-scanner|zizmor|trivy-config|semgrep> <repository> <out dir>
#
#   SCAN_RANGE  the commits gitleaks scans, such as <base>..<head>; without it gitleaks scans the tree
#
#   exit 0  no finding stops the run
#   exit 1  a finding stops it, or an exception is invalid
#   exit 2  the scanner wrote no report, read nothing where files exist, or is unknown
#
# It writes <out>/<tool>.json, the scanner's report, and <out>/<tool>.findings.json, the judged findings.
#
# Why this exists. Every config and ignore path the scanners take is the kit's, and refuse-silencers.sh
# fails a repository tracking a file a scanner would read in its place, so no file a pull request adds can
# loosen a scan, and a scanner that read nothing is not read as clean.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

usage() {
  echo "Usage: scan-source.sh <gitleaks|osv-scanner|zizmor|trivy-config|semgrep> <repository> <out dir>" >&2
  exit 2
}

scan_gitleaks() {
  local repo="$1" report="$2" bin noignore
  bin=$(template_tool gitleaks) || return 2
  noignore=$(mktemp -d)
  local common=(--config "$TEMPLATE_KIT/security/gitleaks.toml" --gitleaks-ignore-path "$noignore" --ignore-gitleaks-allow
    --redact --no-banner --exit-code 0 --report-format json --report-path "$report")
  if [ -n "${SCAN_RANGE:-}" ]; then
    "$bin" git "${common[@]}" "--log-opts=$SCAN_RANGE" "$repo"
  else
    "$bin" dir "${common[@]}" "$repo"
  fi
}

scan_osv() {
  local repo="$1" report="$2" bin
  bin=$(template_tool osv-scanner) || return 2
  "$bin" scan --recursive --all-packages --allow-no-lockfiles --no-ignore --format json \
    --config "$TEMPLATE_KIT/security/osv-scanner-config.toml" --output-file "$report" "$repo"
}

scan_zizmor() {
  local repo="$1" report="$2" bin
  bin=$(template_tool zizmor) || return 2
  "$bin" --no-config --no-ignores --offline --format json --no-exit-codes "$repo" > "$report"
}

scan_trivy_config() {
  local repo="$1" report="$2" bin
  bin=$(template_tool trivy) || return 2
  "$bin" config --config "" --ignorefile "" --include-non-failures --format json --output "$report" "$repo"
}

scan_semgrep() {
  local repo="$1" report="$2" image
  image=$(template_tool semgrep) || return 2
  docker run --rm --network none -v "$repo:/src:ro" -v "$TEMPLATE_KIT:/kit:ro" -w /src "$image" \
    semgrep scan --config /kit/security/semgrep/go --config /kit/security/semgrep/shell \
    --disable-nosem --no-git-ignore --metrics=off --json . > "$report"
}

# A directory git cannot list would count no files, which reads as nothing to scan.
count_or_stop() {
  tracked_count "$1" "$2" && return 0
  echo "ERROR: git cannot list the files of $1, so what the scanner must read is unknown" >&2
  return 2
}

main() {
  [ "$#" -eq 3 ] || usage
  local tool="$1" repo out="$3" expect=-1 status=0
  repo=$(cd "$2" && pwd) || usage
  mkdir -p "$out" || exit 2
  out=$(cd "$out" && pwd)
  local report="$out/$tool.json"
  rm -f "$report"
  case "$tool" in
    gitleaks) scan_gitleaks "$repo" "$report" || status=$? ;;
    osv-scanner)
      expect=$(count_or_stop "$repo" '(^|/)(go\.mod|package-lock\.json|yarn\.lock|pnpm-lock\.yaml|composer\.lock|Cargo\.lock|Gemfile\.lock|poetry\.lock|requirements\.txt)$') || exit 2
      scan_osv "$repo" "$report" || status=$?
      ;;
    zizmor) scan_zizmor "$repo" "$report" || status=$? ;;
    trivy-config)
      expect=$(count_or_stop "$repo" '(^|/)(Dockerfile|Containerfile)[^/]*$|\.tf$') || exit 2
      scan_trivy_config "$repo" "$report" || status=$?
      ;;
    semgrep)
      expect=$(count_or_stop "$repo" '\.(go|sh|bash)$') || exit 2
      scan_semgrep "$repo" "$report" || status=$?
      ;;
    *)
      echo "scan-source.sh: $tool is no scanner the template runs" >&2
      usage
      ;;
  esac
  judge_scan "$tool" "$report" "$out" "$repo" "$expect" "$status"
}

main "$@"
