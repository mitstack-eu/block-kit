#!/usr/bin/env bash
# scan-range.sh names the commits a pull request, merge queue entry or push to the default branch brings, as
# SCAN_RANGE=<base>..<head> in $GITHUB_ENV, and names none for any other event or a push that created its branch.
#
# Usage: EVENT=<event> PR_BASE=.. PR_HEAD=.. QUEUE_BASE=.. QUEUE_HEAD=.. BEFORE=.. REF=.. DEFAULT_BRANCH=.. scan-range.sh
#
# Why this exists. gitleaks scans the commits a run brings, and the image and settings gates judge each finding
# against the base commit's, so every job reading the range names it the same way. A push to another branch moves
# from a commit its author chose, which would let a second push carry what the first brought.
set -euo pipefail

case "${EVENT:-}" in
  pull_request | pull_request_target) base=${PR_BASE:-} head=${PR_HEAD:-} ;;
  merge_group) base=${QUEUE_BASE:-} head=${QUEUE_HEAD:-} ;;
  push)
    base='' head=''
    if [ -n "${DEFAULT_BRANCH:-}" ] && [ "${REF:-}" = "refs/heads/$DEFAULT_BRANCH" ]; then
      base=${BEFORE:-} head=${GITHUB_SHA:-}
    fi
    ;;
  *) base='' head='' ;;
esac
sha='^[0-9a-f]{40}$'
if [[ $base =~ $sha && $head =~ $sha && $base != 0000000000000000000000000000000000000000 ]]; then
  echo "SCAN_RANGE=$base..$head" >> "$GITHUB_ENV"
else
  echo "No commit range for a ${EVENT:-manual} run, so gitleaks scans from where the head left the default branch and every finding is judged as new"
fi
