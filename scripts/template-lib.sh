#!/usr/bin/env bash
# template-lib.sh holds what every gate script of the Go CI template shares: the kit's own root, the pinned
# tools it lists in security/tools.pin, and securitygate, which judges each report.
#
# Usage: source this file from a script in the kit's scripts/ directory, then
#   bin=$(template_tool <name>)
#   securitygate judge -tool <scanner> -report <file> -out <findings.json> ...
#
# Why this exists. Each gate reads its config and pins from the kit it runs from, never from the scanned
# repository, and judges its report by the one stop rule securitygate holds.

TEMPLATE_KIT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
readonly TEMPLATE_KIT

# shellcheck source=scripts/pinned-tool.sh
. "$TEMPLATE_KIT/scripts/pinned-tool.sh"

template_tool() {
  pinned_tool_from "$TEMPLATE_KIT/security/tools.pin" "$1"
}

# securitygate builds the judge once per script run, since its source is the kit's and no released binary exists.
securitygate() {
  if [ -z "${TEMPLATE_SECURITYGATE:-}" ]; then
    TEMPLATE_SECURITYGATE="$(mktemp -d)/securitygate"
    if ! go -C "$TEMPLATE_KIT" build -o "$TEMPLATE_SECURITYGATE" ./security/securitygate; then
      echo "ERROR: securitygate could not be built from $TEMPLATE_KIT" >&2
      return 2
    fi
  fi
  "$TEMPLATE_SECURITYGATE" "$@"
}

# A scanner that wrote no report did not run to the end, so it is never read as clean.
judge_scan() {
  local tool="$1" report="$2" out="$3" repo="$4" expect="${5:--1}" exit="${6:-0}"
  if [ ! -s "$report" ]; then
    echo "ERROR: $tool wrote no report (exit $exit), so it did not run to the end"
    return 2
  fi
  # Every scanner runs with its findings kept out of its exit status, save osv-scanner, whose 1 means it found some.
  if [ "$exit" -ne 0 ] && ! { [ "$tool" = osv-scanner ] && [ "$exit" -eq 1 ]; }; then
    echo "ERROR: $tool exited $exit, so its report cannot be read as complete"
    return 2
  fi
  local strict=()
  [ "${REFUSE_FIXABLE_EXCEPTIONS:-false}" != true ] || strict=(-refuse-fixable-exceptions)
  securitygate judge -tool "$tool" -report "$report" -out "$out/$tool.findings.json" \
    -exceptions "$repo/security/exceptions.yaml" -expect-files "$expect" "${strict[@]}" 2>&1
}

# known_login refuses a login method the template does not list, since each listed one uses a short-lived
# credential and any other would mean a stored secret.
known_login() {
  case "$1" in
    github-packages | ecr) return 0 ;;
  esac
  echo "ERROR: the login method $1 is not one the template lists: github-packages, ecr" >&2
  return 2
}

# registry_login logs crane in to the registry's host, which cosign then reads too.
registry_login() {
  local crane="$1" host="${2%%/*}" login="$3" status=0
  known_login "$login" || return 2
  case "$login" in
    github-packages) printf '%s' "${REGISTRY_TOKEN:-}" | "$crane" auth login "$host" -u "${GITHUB_ACTOR:-}" --password-stdin || status=1 ;;
    ecr) aws ecr get-login-password --region "${AWS_REGION:-}" | "$crane" auth login "$host" -u AWS --password-stdin || status=1 ;;
  esac
  [ "$status" -eq 0 ] || echo "FAIL: logging in to $host by $login failed"
  return "$status"
}

# A keyless signature from a GitHub Actions run carries a certificate this issuer granted.
readonly SIGNER_ISSUER=https://token.actions.githubusercontent.com

signed_as() {
  local cosign="$1" identity="$2" ref="$3"
  "$cosign" verify --certificate-identity "$identity" --certificate-oidc-issuer "$SIGNER_ISSUER" "$ref" >/dev/null
}

tracked_count() {
  local files
  # Without -z git quotes a name holding a special character, so a pattern ending in $ would miss that file.
  files=$(set -o pipefail; git -C "$1" ls-files -z 2>/dev/null | tr '\0' '\n') || return 2
  [ -z "${3:-}" ] || files=$(grep -Ev "$3" <<<"$files")
  grep -Ec "$2" <<<"$files" || true
}
