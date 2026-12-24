# shellcheck shell=bash
# lib.sh — what the scripts of the check actions share: the refusal, the shape
# of an input, one call with a token, and a folder removed when the script ends.
#
# Usage: . lib.sh
#
# Why this exists. Each script holds a token, so all of them keep it off the
# command line, leave none on the disk, and refuse an input that would change
# the address they call.

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# refuse fails the step with an error GitHub shows on the run.
refuse() {
  echo "::error::$1"
  exit 1
}

# hold INPUT VALUE SHAPE WHAT refuses a value of another shape, without printing it, since a line of it could be a command to the runner.
hold() {
  [[ "$2" =~ ^$3$ ]] || refuse "the input $1 is no $4"
}

hold_repository() {
  hold repository "$REPOSITORY" '[A-Za-z0-9_][A-Za-z0-9_.-]*/[A-Za-z0-9_.-]*[A-Za-z0-9_-][A-Za-z0-9_.-]*' "repository as owner/name"
}

# call WHO BEARER CURL-ARGUMENT... sets status, and keeps the answer for field.
call() {
  local who="$1" bearer="$2"
  shift 2
  status="$(curl -sS -m 20 -o "$work/answer" -w '%{http_code}' -H @<(printf 'Authorization: %s\n' "$bearer") "$@")" ||
    refuse "$who cannot be reached"
}

accepted() {
  [[ "$status" == 2?? ]]
}

# field NAME prints one field of the answer, and nothing when the answer has none.
field() {
  jq -r --arg field "$1" '.[$field] // empty' "$work/answer" 2>/dev/null
}
