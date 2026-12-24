#!/usr/bin/env bash
# open-check.sh — open a check on a commit, so its pull request shows the check
# as running.
#
# Usage: open-check.sh
#
#   TOKEN       a token that may write checks in the repository
#   REPOSITORY  the repository that holds the commit, as owner/name
#   COMMIT      the commit, by its 40 characters
#   NAME        the check's name
#
# It writes id= to GITHUB_OUTPUT, the id close-check.sh takes.
#
# Why this exists. The open-check action runs it, so a workflow that runs in one
# repository can report on a commit of another.
set -euo pipefail
# shellcheck source=scripts/check-actions/lib.sh
. "${BASH_SOURCE[0]%/*}/lib.sh"

hold_repository
hold commit "$COMMIT" '[0-9a-f]{40}' "commit by its 40 characters"
call "GitHub, asked to open the check on $REPOSITORY," "Bearer $TOKEN" -X POST \
  -d "$(jq -nc --arg name "$NAME" --arg sha "$COMMIT" '{name: $name, head_sha: $sha, status: "in_progress"}')" \
  "https://api.github.com/repos/$REPOSITORY/check-runs"
id="$(field id || true)"
accepted && [[ "$id" =~ ^[0-9]+$ ]] || refuse "GitHub answered $status when asked to open the check on $REPOSITORY"
printf 'id=%s\n' "$id" >> "$GITHUB_OUTPUT"
