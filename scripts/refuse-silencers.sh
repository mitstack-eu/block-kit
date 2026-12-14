#!/usr/bin/env bash
# refuse-silencers.sh fails a repository that tracks a file able to silence one of the template's scans, and
# checks every entry of its security/exceptions.yaml.
#
# Usage: refuse-silencers.sh <repository>
#
#   exit 0  no silencing file, and every exception is complete and unexpired
#   exit 1  a silencing file, an inline trivy or tfsec ignore or a Go nolint directive is tracked, or an
#           exception is invalid, each named
#   exit 2  git cannot list the repository's files
#
# Why this exists. The scanners read ignore files and inline ignores from the tree they scan, and
# golangci-lint drops a finding a //nolint comment marks, so a pull request could hide its own finding;
# security/exceptions.yaml, with a reason, a proof and an expiry, is the only way to accept one.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

readonly SILENCERS='(^|/)(\.gitleaksignore|\.gitleaks\.toml|\.trivyignore(\.yaml)?|trivy\.ya?ml|trivy-secret\.ya?ml|\.semgrepignore|osv-scanner\.toml|\.?zizmor\.ya?ml)$'
readonly CONFIG_FILES='(^|/)(Dockerfile|Containerfile)[^/]*$|\.(ya?ml|tf|json)$'
readonly INLINE_IGNORES='trivy:ignore|tfsec:ignore'
# golangci-lint reads a nolint directive with or without a space after the slashes.
readonly NOLINT='//[[:space:]]*nolint([^[:alnum:]_]|$)'

main() {
  local repo="${1:?usage: refuse-silencers.sh <repository>}" status=0 path marker listed
  listed=$(mktemp)
  if ! git -C "$repo" ls-files -z > "$listed" 2>/dev/null; then
    echo "ERROR: git cannot list the files of $repo, so a silencing file there would go unseen"
    return 2
  fi
  while IFS= read -r path; do
    echo "FAIL: $path would silence a scan; accept a finding in security/exceptions.yaml instead"
    status=1
  done < <(grep -zE "$SILENCERS" "$listed" | tr '\0' '\n')
  while IFS=: read -r path marker; do
    echo "FAIL: $path holds a $marker comment, which would silence the config scan"
    status=1
  done < <(grep -zE "$CONFIG_FILES" "$listed" | (cd "$repo" && xargs -0r grep -oHE "$INLINE_IGNORES" --) | sort -u)
  while IFS= read -r path; do
    echo "FAIL: $path holds a //nolint directive, which would silence the linter; fix what it reports instead"
    status=1
  done < <(grep -zE '\.go$' "$listed" | (cd "$repo" && xargs -0r grep -lE "$NOLINT" --))
  rm -f "$listed"
  if [ -f "$repo/security/exceptions.yaml" ]; then
    securitygate exceptions -file "$repo/security/exceptions.yaml" 2>&1 || status=1
  fi
  [ "$status" -ne 0 ] || echo "ok: no file silences a scan, and every exception holds"
  return "$status"
}

main "$@"
