#!/usr/bin/env bash
# go-version-file.sh names the tracked go.mod of a repository that asks for the newest Go, by its toolchain
# line or else its go line, wherever the repository's modules sit.
#
# Usage: go-version-file.sh <repository>
#
#   GITHUB_OUTPUT  when set, the go.mod's path from the repository's root is appended to it as file=<path>
#
#   exit 0  a go.mod was named
#   exit 1  the repository holds no go.mod outside a testdata or vendor directory
#   exit 2  the call was wrong, or git cannot list the repository's files
#
# Why this exists. setup-go reads one go.mod, and a repository whose modules all sit in subfolders has none at
# its root, so the template sets up the Go its most demanding module needs, which builds every other module.
set -euo pipefail

usage() {
  echo "Usage: go-version-file.sh <repository>" >&2
  exit 2
}

# go_wanted prints the Go version a go.mod asks for, its toolchain line winning over its go line as in setup-go.
go_wanted() {
  local toolchain go
  toolchain=$(sed -nE 's/^toolchain[[:space:]]+go([0-9][^[:space:]]*).*/\1/p' "$1" | head -n 1)
  go=$(sed -nE 's/^go[[:space:]]+([0-9][^[:space:]]*).*/\1/p' "$1" | head -n 1)
  printf '%s\n' "${toolchain:-${go:-0}}"
}

main() {
  [ "$#" -eq 1 ] || usage
  local repo="$1" files mods mod wanted="" newest
  if ! files=$(git -C "$repo" ls-files); then
    echo "ERROR: git cannot list the tracked files of $repo" >&2
    exit 2
  fi
  mods=$(grep -E '(^|/)go\.mod$' <<<"$files" | grep -Ev '(^|/)(testdata|vendor)/') || true
  if [ -z "$mods" ]; then
    echo "FAIL: $repo holds no go.mod outside a testdata or vendor directory, so no Go version can be named"
    exit 1
  fi
  while IFS= read -r mod; do
    wanted+="$(go_wanted "$repo/$mod") $mod"$'\n'
  done <<<"$mods"
  newest=$(printf '%s' "$wanted" | sort -k1,1V | tail -n 1 | cut -d' ' -f2-)
  echo "Go is set up from $newest, the go.mod asking for the newest Go"
  [ -z "${GITHUB_OUTPUT:-}" ] || printf 'file=%s\n' "$newest" >>"$GITHUB_OUTPUT"
}

main "$@"
