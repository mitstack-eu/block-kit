#!/usr/bin/env bash
# refuse-silencers.sh fails a repository that tracks a file able to silence one of the template's scans, and
# checks every entry of its security/exceptions.yaml.
#
# Usage: refuse-silencers.sh <repository>
#
#   exit 0  no silencing file, and every exception is complete and unexpired
#   exit 1  a silencing file or an inline trivy ignore is tracked, or an exception is invalid, each named
#
# Why this exists. The scanners read ignore files and inline ignores from the tree they scan, so a pull
# request could hide its own finding; security/exceptions.yaml, with a reason, a proof and an expiry, is the
# only way to accept one.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

readonly SILENCERS='(^|/)(\.gitleaksignore|\.gitleaks\.toml|\.trivyignore(\.yaml)?|trivy\.ya?ml|\.semgrepignore|osv-scanner\.toml|\.?zizmor\.ya?ml)$'
readonly CONFIG_FILES='(^|/)(Dockerfile|Containerfile)[^/]*$|\.(ya?ml|tf|json)$'

main() {
  local repo="${1:?usage: refuse-silencers.sh <repository>}" status=0 path
  while IFS= read -r path; do
    echo "FAIL: $path would silence a scan; accept a finding in security/exceptions.yaml instead"
    status=1
  done < <(git -C "$repo" ls-files | grep -E "$SILENCERS")
  while IFS= read -r path; do
    echo "FAIL: $path holds a trivy:ignore comment, which would silence the config scan"
    status=1
  done < <(git -C "$repo" ls-files -z | grep -zE "$CONFIG_FILES" | (cd "$repo" && xargs -0r grep -l 'trivy:ignore' --))
  if [ -f "$repo/security/exceptions.yaml" ]; then
    securitygate exceptions -file "$repo/security/exceptions.yaml" 2>&1 || status=1
  fi
  [ "$status" -ne 0 ] || echo "ok: no file silences a scan, and every exception holds"
  return "$status"
}

main "$@"
