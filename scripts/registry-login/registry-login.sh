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
# logout logs Docker out and revokes the OpenBao token, which revokes the
# robot's lease. Both mask every secret before using it.
#
# Why this exists. The registry-login action runs it, so every workflow that
# pushes to a registry by this method runs one tested login.
set -euo pipefail

readonly METHOD=openbao-jwt
readonly DEFAULT_TIMEOUT=30
readonly MAX_TIMEOUT=300
readonly ROLE_PREFIX=github-
# An OpenBao error answer is echoed at most this long, on one line.
readonly ERROR_EXCERPT_BYTES=300

work=""

fail() {
  echo "registry-login: $*" >&2
  exit 1
}

mask() {
  echo "::add-mask::$1"
}

# excerpt prints an answer's errors on one line, or its first bytes when it holds none.
excerpt() {
  local file="$1" errors
  errors=$(jq -c '.errors // empty' "$file" 2>/dev/null || true)
  [ -n "$errors" ] || errors=$(head -c "$ERROR_EXCERPT_BYTES" "$file" 2>/dev/null || true)
  printf '%s' "$errors" | tr -d '\r\n' | head -c "$ERROR_EXCERPT_BYTES"
}

check_inputs() {
  [ "${REGISTRY_LOGIN_METHOD:-}" = "$METHOD" ] ||
    fail "the method '${REGISTRY_LOGIN_METHOD:-}' is not one this action runs; it runs $METHOD"
  [ -n "${REGISTRY_LOGIN_ADDRESS:-}" ] || fail "the input login-address is empty; pass the registry's loginAddress"
  [[ "$REGISTRY_LOGIN_ADDRESS" =~ ^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?$ ]] ||
    fail "the input login-address must be https://host or https://host:port, with no path"
  [ -n "${REGISTRY_LOGIN_REGISTRY:-}" ] || fail "the input registry is empty; pass the registry's registryHost"
  [[ "$REGISTRY_LOGIN_REGISTRY" =~ ^[A-Za-z0-9.-]+(:[0-9]{1,5})?$ ]] ||
    fail "the input registry must be host or host:port, with no scheme or path"
  timeout="${REGISTRY_LOGIN_TIMEOUT:-$DEFAULT_TIMEOUT}"
  if ! [[ "$timeout" =~ ^[1-9][0-9]{0,2}$ ]] || [ "$timeout" -gt "$MAX_TIMEOUT" ]; then
    fail "the input timeout-seconds must be a whole number of seconds from 1 to $MAX_TIMEOUT"
  fi
  address="$REGISTRY_LOGIN_ADDRESS"
  registry="$REGISTRY_LOGIN_REGISTRY"
  state="${RUNNER_TEMP:?RUNNER_TEMP is unset, so this is no GitHub Actions runner}/registry-login/${registry//:/_}.token"
}

# call runs one bounded curl, writing the answer to $work/answer and printing its status code.
call() {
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
  jwt=$(jq -r '.value // empty' "$work/answer")
  [ -n "$jwt" ] || fail "GitHub's token service answered no identity token"
  mask "$jwt"
}

openbao_login() {
  local code
  jq -n --arg role "$role" --arg jwt "$jwt" '{role: $role, jwt: $jwt}' > "$work/login.json"
  code=$(call -X POST --data "@$work/login.json" "$address/v1/auth/jwt/login") ||
    fail "OpenBao at $address did not answer the login of role $role within ${timeout}s"
  [ "$code" = 200 ] || fail "OpenBao at $address refused the login of role $role with $code: $(excerpt "$work/answer")"
  bao_token=$(jq -r '.auth.client_token // empty' "$work/answer")
  [ -n "$bao_token" ] || fail "OpenBao at $address answered the login of role $role with no token"
  mask "$bao_token"
  mkdir -p "$(dirname "$state")"
  printf 'X-Vault-Token: %s\n' "$bao_token" > "$state"
}

read_robot() {
  local code
  code=$(call -H "@$state" "$address/v1/harbor/creds/$role") ||
    fail "OpenBao at $address did not answer the read of harbor/creds/$role within ${timeout}s"
  [ "$code" = 200 ] || fail "OpenBao at $address refused the read of harbor/creds/$role with $code: $(excerpt "$work/answer")"
  robot_name=$(jq -r '.data.name // empty' "$work/answer")
  robot_secret=$(jq -r '.data.secret // empty' "$work/answer")
  if [ -z "$robot_name" ] || [ -z "$robot_secret" ]; then
    fail "OpenBao at $address answered harbor/creds/$role with no robot"
  fi
  mask "$robot_secret"
}

login() {
  [[ "${GITHUB_REPOSITORY_ID:-}" =~ ^[0-9]+$ ]] || fail "GITHUB_REPOSITORY_ID '${GITHUB_REPOSITORY_ID:-}' is no numeric repository id"
  role="$ROLE_PREFIX$GITHUB_REPOSITORY_ID"
  identity_token
  openbao_login
  read_robot
  printf '%s\n' "$robot_secret" | docker login "$registry" --username "$robot_name" --password-stdin ||
    fail "Docker refused the login of $robot_name to $registry"
  echo "registry-login: logged in to $registry as $robot_name through OpenBao at $address, for this run alone"
}

logout() {
  local docker_status=0 code
  docker logout "$registry" || docker_status=$?
  if [ ! -f "$state" ]; then
    echo "registry-login: this run holds no OpenBao token for $registry, so there is nothing to revoke"
    return "$docker_status"
  fi
  code=$(call -X POST -H "@$state" "$address/v1/auth/token/revoke-self") ||
    fail "OpenBao at $address did not answer the revoke within ${timeout}s; the login ends when its lease does"
  case "$code" in
    200 | 204) ;;
    *) fail "OpenBao at $address refused the revoke with $code: $(excerpt "$work/answer")" ;;
  esac
  rm -f "$state"
  echo "registry-login: OpenBao at $address revoked this run's token, and with it the registry login for $registry"
  return "$docker_status"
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
  trap 'rm -rf "$work"' EXIT
  "$mode"
}

main "$@"
