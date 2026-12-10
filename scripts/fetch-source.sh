#!/usr/bin/env bash
# fetch-source.sh exchanges the run's identity for a token that reads one repository, checks out one commit
# of it with its whole history, and packs the tree with its git metadata into <out dir>/source.tar.
#
# Usage: fetch-source.sh <owner/name> <ref> <out dir>
#
#   <ref>                          a commit, branch or tag; empty checks out the default branch's head
#   CHECKOUT_TOKEN_URL             the route that answers {"token": ..} for {"repo": .., "purpose": "checkout"}
#   CHECKOUT_TOKEN_AUDIENCE        the audience the run's OIDC token is minted for
#   ACTIONS_ID_TOKEN_REQUEST_URL   GitHub's identity request, set in a job granted id-token: write, with
#   ACTIONS_ID_TOKEN_REQUEST_TOKEN its bearer
#   GITHUB_SERVER_URL              where <owner/name> is cloned from
#
#   exit 0  <out>/source.tar is written, and commit= and repository= are appended to GITHUB_OUTPUT when set
#   exit 1  the identity, the exchange or the checkout failed, naming which
#   exit 2  an argument is missing or malformed, the route or its audience is missing, or the route is no https address
#
# Why this exists. The job that holds the run's identity runs none of the code it fetches, and the token
# reaches git only through its environment, so neither the tree nor the artifact holds a credential.
set -uo pipefail

usage() {
  echo "Usage: fetch-source.sh <owner/name> <ref> <out dir>" >&2
  exit 2
}

# header_file writes one HTTP header to a private file in the work folder, so curl reads it without the value
# in its arguments and the folder's removal takes it.
header_file() {
  local file
  file=$(mktemp -p "$1") || return 1
  printf '%s\n' "$2" > "$file"
  echo "$file"
}

# ask reads one bounded HTTP answer, keeping the body of a refusal so the failure can say why.
ask() {
  curl -sS --fail-with-body --connect-timeout 10 --max-time 60 "$@"
}

main() {
  [ "$#" -eq 3 ] || usage
  local repo="$1" ref="$2" out="$3" work audience reply oidc token basic commit
  [[ $repo =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || { echo "ERROR: $repo is no <owner>/<name>" >&2; exit 2; }
  # git reads a leading dash as an option, in the job that holds the exchanged token.
  [[ $ref != -* ]] || { echo "ERROR: the ref $ref starts with a dash, so git would read it as an option" >&2; exit 2; }
  if [ -z "${CHECKOUT_TOKEN_URL:-}" ]; then
    echo "ERROR: $repo is named but the checkout-token-url input is empty, so no token can read it" >&2
    exit 2
  fi
  [[ $CHECKOUT_TOKEN_URL == https://* ]] || { echo "ERROR: the checkout-token-url $CHECKOUT_TOKEN_URL is no https address, so the run's identity token would cross the network unencrypted" >&2; exit 2; }
  if [ -z "${CHECKOUT_TOKEN_AUDIENCE:-}" ]; then
    echo "ERROR: $repo is named but the checkout-token-audience input is empty, so no identity can be minted for the route" >&2
    exit 2
  fi
  mkdir -p "$out" && out=$(cd "$out" && pwd) || exit 2
  work=$(mktemp -d) || exit 1
  # shellcheck disable=SC2064 # the folder is fixed once made
  trap "rm -rf '$work'" EXIT

  audience=$(jq -rn --arg a "$CHECKOUT_TOKEN_AUDIENCE" '$a | @uri')
  if ! reply=$(ask -H "@$(header_file "$work" "Authorization: Bearer ${ACTIONS_ID_TOKEN_REQUEST_TOKEN:-}")" \
      "${ACTIONS_ID_TOKEN_REQUEST_URL:-}&audience=$audience") || ! oidc=$(jq -er '.value // empty' <<<"$reply" 2>/dev/null); then
    echo "FAIL: the run's OIDC token could not be read; the job must grant id-token: write" >&2
    exit 1
  fi
  echo "::add-mask::$oidc"

  if ! reply=$(ask -X POST -H "@$(header_file "$work" "Authorization: Bearer $oidc")" -H "Content-Type: application/json" \
      --data "$(jq -cn --arg r "$repo" '{repo: $r, purpose: "checkout"}')" "$CHECKOUT_TOKEN_URL"); then
    echo "FAIL: the checkout-token route $CHECKOUT_TOKEN_URL refused a token reading $repo: $reply" >&2
    exit 1
  fi
  # The answer is never printed, since a token under another key would reach the log unmasked.
  if ! token=$(jq -er '.token // empty' <<<"$reply" 2>/dev/null); then
    echo "FAIL: the checkout-token route $CHECKOUT_TOKEN_URL answered with no token reading $repo" >&2
    exit 1
  fi
  echo "::add-mask::$token"
  basic=$(printf 'x-access-token:%s' "$token" | base64 -w0)
  echo "::add-mask::$basic"

  # Assignments before the command hand git the header in its environment and put it in no process's arguments.
  authed_git() { GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0="http.${GITHUB_SERVER_URL:-}/.extraheader" GIT_CONFIG_VALUE_0="AUTHORIZATION: basic $basic" git "$@"; }
  if ! authed_git clone --quiet --no-checkout "${GITHUB_SERVER_URL:-}/$repo" "$work/src"; then
    echo "FAIL: $repo could not be cloned from ${GITHUB_SERVER_URL:-} with the exchanged token"
    exit 1
  fi
  if [ -z "$ref" ]; then
    commit=$(git -C "$work/src" rev-parse --verify -q "origin/HEAD^{commit}")
  elif ! commit=$(git -C "$work/src" rev-parse --verify -q "$ref^{commit}"); then
    commit=""
    authed_git -C "$work/src" fetch --quiet origin "$ref" && commit=$(git -C "$work/src" rev-parse --verify -q "FETCH_HEAD^{commit}")
  fi
  if [ -z "$commit" ] || ! git -C "$work/src" checkout --quiet --detach "$commit"; then
    echo "FAIL: $repo holds no commit ${ref:-at its default branch} to check out"
    exit 1
  fi
  if ! tar -cf "$out/source.tar" -C "$work/src" .; then
    echo "FAIL: the checkout of $repo could not be packed"
    exit 1
  fi
  echo "ok: $repo checked out at $commit"
  [ -z "${GITHUB_OUTPUT:-}" ] || printf 'commit=%s\nrepository=%s\n' "$commit" "$repo" >> "$GITHUB_OUTPUT"
}

main "$@"
