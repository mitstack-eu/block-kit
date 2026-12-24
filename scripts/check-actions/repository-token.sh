#!/usr/bin/env bash
# repository-token.sh — ask a CI dispatcher for a short-lived token to one
# repository, with the run's GitHub identity as the proof of who asks.
#
# Usage: repository-token.sh
#
#   REPOSITORY    the repository the token is for, as owner/name
#   DISPATCHER    the dispatcher's base address, an https address
#   AUDIENCE      the audience the dispatcher expects in the identity token
#   WHEN_REFUSED  the sentence added to the error when the dispatcher answers 403
#
# It writes token= to GITHUB_OUTPUT, and masks every token before using it.
#
# Why this exists. The repository-token action runs it, so every workflow that
# works on a repository other than its own gets its token by one tested exchange.
set -euo pipefail
# shellcheck source=scripts/check-actions/lib.sh
. "${BASH_SOURCE[0]%/*}/lib.sh"

# ask WHO FIELD BEARER CURL-ARGUMENT... sets answer to the field of a 2xx JSON answer, and masks it before anything can print it.
ask() {
  local who="$1" field="$2" bearer="$3"
  shift 3
  call "$who" "$bearer" "$@"
  [ "$status" != 403 ] || refuse "$who answered 403$advice"
  accepted || refuse "$who answered $status"
  answer="$(field "$field")" || refuse "$who answered $status with no JSON"
  # The mask covers one line, so a token of more would reach the log.
  [[ "$answer" =~ ^[^[:space:]]+$ ]] || refuse "$who answered $status with no $field"
  echo "::add-mask::$answer"
}

hold_repository
hold dispatcher "$DISPATCHER" 'https://[^[:space:]?#]+' "https address"
hold audience "$AUDIENCE" '.+' "name"
[ -n "${ACTIONS_ID_TOKEN_REQUEST_URL:-}" ] || refuse "GitHub offers this job no identity token, so the job has to grant id-token: write"
advice=""
ask "GitHub's identity service" value "bearer $ACTIONS_ID_TOKEN_REQUEST_TOKEN" \
  "$ACTIONS_ID_TOKEN_REQUEST_URL&audience=$(jq -rn --arg audience "$AUDIENCE" '$audience | @uri')"
advice=". $WHEN_REFUSED"
ask "the dispatcher, asked for a token to $REPOSITORY," token "Bearer $answer" -X POST -H 'Content-Type: application/json' \
  -d "$(jq -nc --arg repo "$REPOSITORY" '{repo: $repo}')" "${DISPATCHER%/}/repo-token"
printf 'token=%s\n' "$answer" >> "$GITHUB_OUTPUT"
