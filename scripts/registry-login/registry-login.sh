#!/usr/bin/env bash
# registry-login.sh — log a GitHub Actions run in to a registry by the
# openbao-jwt method, and end that login with the run.
#
# Usage: registry-login.sh login|logout
#
#   REGISTRY_LOGIN_METHOD    the registry's loginMethod, which must be openbao-jwt
#   REGISTRY_LOGIN_ADDRESS   the registry's loginAddress, OpenBao's https://host[:port]
#   REGISTRY_LOGIN_REGISTRY  the registry's registryHost, host[:port]
#   REGISTRY_LOGIN_TIMEOUT   seconds each call to GitHub or OpenBao may take (30)
#
# login asks GitHub for an identity token whose audience is the login address,
# logs in at OpenBao with the role github-<repository id>, reads a robot from
# harbor/creds/<role> and hands its secret to `docker login --password-stdin`.
# A login that fails once OpenBao has issued its token revokes that token.
# logout logs Docker out and revokes the OpenBao token, which revokes the
# robot's lease. Both mask every secret before using it.
#
# Why this exists. The registry-login action and publish-block.yml run it, so
# every workflow that pushes to a registry by this method runs one tested login.
set -euo pipefail

readonly METHOD=openbao-jwt
readonly DEFAULT_TIMEOUT=30
readonly MAX_TIMEOUT=300
readonly ROLE_PREFIX=github-
# An error answer from GitHub or OpenBao is echoed at most this long, on one line.
readonly ERROR_EXCERPT_BYTES=300
readonly HOST='[A-Za-z0-9][A-Za-z0-9.-]*(:[0-9]{1,5})?'

work=""

fail() {
  echo "registry-login: $*" >&2
  exit 1
}

mask() {
  echo "::add-mask::$1"
}

excerpt() {
  local file="$1" errors
  errors=$(jq -c '.errors // empty' "$file" 2>/dev/null || true)
  [ -n "$errors" ] || errors=$(head -c "$ERROR_EXCERPT_BYTES" "$file" 2>/dev/null || true)
  printf '%s' "$errors" | tr -d '\r\n' | head -c "$ERROR_EXCERPT_BYTES"
}

# field prints nothing for an answer that is no JSON, so the caller's check names the call that failed.
field() {
  jq -r "$1 // empty" "$work/answer" 2>/dev/null || true
}

check_inputs() {
  [ "${REGISTRY_LOGIN_METHOD:-}" = "$METHOD" ] ||
    fail "the method '${REGISTRY_LOGIN_METHOD:-}' is not one this action runs; it runs $METHOD"
  [ -n "${REGISTRY_LOGIN_ADDRESS:-}" ] || fail "the input login-address is empty; pass the registry's loginAddress"
  [[ "$REGISTRY_LOGIN_ADDRESS" =~ ^https://$HOST$ ]] ||
    fail "the input login-address must be https://host or https://host:port, with no path"
  [ -n "${REGISTRY_LOGIN_REGISTRY:-}" ] || fail "the input registry is empty; pass the registry's registryHost"
  [[ "$REGISTRY_LOGIN_REGISTRY" =~ ^$HOST$ ]] ||
    fail "the input registry must be host or host:port, with no scheme or path"
  timeout="${REGISTRY_LOGIN_TIMEOUT:-$DEFAULT_TIMEOUT}"
  if ! [[ "$timeout" =~ ^[1-9][0-9]{0,2}$ ]] || [ "$timeout" -gt "$MAX_TIMEOUT" ]; then
    fail "the input timeout-seconds must be a whole number of seconds from 1 to $MAX_TIMEOUT"
  fi
  address="$REGISTRY_LOGIN_ADDRESS"
  registry="$REGISTRY_LOGIN_REGISTRY"
  state="${RUNNER_TEMP:?RUNNER_TEMP is unset, so this is no GitHub Actions runner}/registry-login/${registry//:/_}.token"
}

call() {
  rm -f "$work/answer"
  curl -sS --proto =https --connect-timeout "$timeout" --max-time "$timeout" \
    -o "$work/answer" -w '%{http_code}' "$@"
}

identity_token() {
  if [ -z "${ACTIONS_ID_TOKEN_REQUEST_URL:-}" ] || [ -z "${ACTIONS_ID_TOKEN_REQUEST_TOKEN:-}" ]; then
    fail "GitHub offers this job no identity token; give the job 'permissions: id-token: write'"
  fi
  local audience code
  audience=$(jq -rn --arg a "$address" '$a | @uri')
  printf 'Authorization: bearer %s\n' "$ACTIONS_ID_TOKEN_REQUEST_TOKEN" > "$work/github.header"
  code=$(call -H "@$work/github.header" "$ACTIONS_ID_TOKEN_REQUEST_URL&audience=$audience") ||
    fail "GitHub's token service did not answer within ${timeout}s"
  [ "$code" = 200 ] || fail "GitHub's token service refused an identity token with $code: $(excerpt "$work/answer")"
  jwt=$(field .value)
  [ -n "$jwt" ] || fail "GitHub's token service answered no identity token"
  mask "$jwt"
  printf '%s' "$jwt" > "$work/jwt"
}

openbao_login() {
  local code
  jq -n --arg role "$role" --rawfile jwt "$work/jwt" '{role: $role, jwt: $jwt}' > "$work/login.json"
  code=$(call -X POST --data "@$work/login.json" "$address/v1/auth/jwt/login") ||
    fail "OpenBao at $address did not answer the login of role $role within ${timeout}s; a token it issued meanwhile lives until its TTL ends"
  [ "$code" = 200 ] || fail "OpenBao at $address refused the login of role $role with $code: $(excerpt "$work/answer")"
  bao_token=$(field .auth.client_token)
  [ -n "$bao_token" ] || fail "OpenBao at $address answered the login of role $role with no token"
  mask "$bao_token"
  printf 'X-Vault-Token: %s\n' "$bao_token" > "$work/token.header"
  mkdir -p "$(dirname "$state")"
  cp "$work/token.header" "$state"
}

read_robot() {
  local code
  code=$(call -H "@$work/token.header" "$address/v1/harbor/creds/$role") ||
    fail "OpenBao at $address did not answer the read of harbor/creds/$role within ${timeout}s"
  [ "$code" = 200 ] || fail "OpenBao at $address refused the read of harbor/creds/$role with $code: $(excerpt "$work/answer")"
  robot_name=$(field .data.name)
  robot_secret=$(field .data.secret)
  if [ -z "$robot_name" ] || [ -z "$robot_secret" ]; then
    fail "OpenBao at $address answered harbor/creds/$role with no robot"
  fi
  mask "$robot_secret"
}

# revoke reads a 403 as a token OpenBao no longer knows, such as one past its lease, whose login has already ended.
revoke() {
  local code
  if ! code=$(call -X POST -H "@$1" "$address/v1/auth/token/revoke-self"); then
    echo "registry-login: OpenBao at $address did not answer the revoke within ${timeout}s; the login ends when its lease does" >&2
    return 1
  fi
  case "$code" in
    200 | 204) echo "registry-login: OpenBao at $address revoked this run's token, and with it the registry login for $registry" ;;
    403) echo "registry-login: OpenBao at $address no longer knows this run's token, so its registry login has already ended" ;;
    *)
      echo "registry-login: OpenBao at $address refused the revoke with $code: $(excerpt "$work/answer")" >&2
      return 1
      ;;
  esac
}

login() {
  [[ "${GITHUB_REPOSITORY_ID:-}" =~ ^[0-9]+$ ]] || fail "GITHUB_REPOSITORY_ID '${GITHUB_REPOSITORY_ID:-}' is no numeric repository id"
  [ ! -f "$state" ] || fail "this run already holds an OpenBao token for $registry; run logout before logging in again"
  role="$ROLE_PREFIX$GITHUB_REPOSITORY_ID"
  identity_token
  openbao_login
  read_robot
  printf '%s\n' "$robot_secret" | docker login "$registry" --username "$robot_name" --password-stdin ||
    fail "Docker refused the login of $robot_name to $registry"
  rm -f "$work/token.header"
  echo "registry-login: logged in to $registry as $robot_name through OpenBao at $address, for this run alone"
}

logout() {
  local docker_status=0
  docker logout "$registry" || docker_status=$?
  if [ ! -f "$state" ]; then
    echo "registry-login: this run holds no OpenBao token for $registry, so there is nothing to revoke"
    return "$docker_status"
  fi
  revoke "$state" || exit 1
  rm -f "$state"
  return "$docker_status"
}

# finish revokes the token of a login that failed after OpenBao issued it, and keeps it recorded for logout when that revoke fails.
finish() {
  if [ -s "$work/token.header" ]; then
    if revoke "$work/token.header"; then
      rm -f "$state"
    else
      echo "registry-login: the token stays recorded, so the logout step revokes it" >&2
    fi
  fi
  rm -rf "$work"
}

main() {
  local mode="${1:-}"
  case "$mode" in
    login | logout) ;;
    *) fail "usage: registry-login.sh login or logout, not '$mode'" ;;
  esac
  check_inputs
  umask 077
  work=$(mktemp -d)
  trap finish EXIT
  "$mode"
}

main "$@"
