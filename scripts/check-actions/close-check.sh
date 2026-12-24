#!/usr/bin/env bash
# close-check.sh — close a check open-check.sh opened, with the job's result
# and a summary read from a file.
#
# Usage: close-check.sh
#
#   TOKEN       a token that may write checks in the repository
#   REPOSITORY  the repository that holds the check, as owner/name
#   CHECK       the check's id
#   CONCLUSION  the job's result, as job.status names it
#   TITLE       the title above the summary
#   REPORT      the file that holds the summary; when it is empty or cannot be
#               read, the summary is a line that points at the job's log
#
# Why this exists. The close-check action runs it, so a job can close the check
# it opened and show its result on the commit.
set -euo pipefail
# shellcheck source=scripts/check-actions/lib.sh
. "${BASH_SOURCE[0]%/*}/lib.sh"

hold_repository
hold check "$CHECK" '[0-9]+' "id of a check"
summary="$work/summary" update="$work/update"
cat -- "$REPORT" > "$summary" 2>/dev/null || true
[ -s "$summary" ] || echo "The job ended with $CONCLUSION, and its log says more." > "$summary"
# GitHub takes at most 65535 characters of summary, and jq -R breaks a character of several bytes that --rawfile keeps whole.
jq -nc --arg conclusion "$CONCLUSION" --arg title "$TITLE" --rawfile summary "$summary" \
  '{status: "completed", conclusion: $conclusion, output: {title: $title, summary: $summary[:60000]}}' > "$update"
call "GitHub, asked to close the check on $REPOSITORY," "Bearer $TOKEN" -X PATCH -d "@$update" \
  "https://api.github.com/repos/$REPOSITORY/check-runs/$CHECK"
accepted || refuse "GitHub answered $status when asked to close the check on $REPOSITORY"
