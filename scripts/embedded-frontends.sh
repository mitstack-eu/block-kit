#!/usr/bin/env bash
# embedded-frontends.sh finds each frontend whose built folder a Go package embeds and the tree lacks, and
# builds it, so the Go build and tests that follow find what they embed.
#
# Usage: embedded-frontends.sh list <repository>
#        embedded-frontends.sh build <repository>
#
#   list   prints each frontend's folder from the repository's root, one per line, and appends to
#          GITHUB_OUTPUT, when set, found=true or found=false and, when one is found, the Node the first
#          frontend declares as node-version-file=<path>, or else the kit's default as node-version=<major>
#   build  installs each frontend's packages, with npm ci from a lockfile or npm install without one, runs
#          its build script, and checks that every folder the Go code embeds from it now exists
#
#   exit 0  every frontend was listed, or built with each embedded folder in place
#   exit 1  a frontend has no build script, its install or build failed, or its build left an embedded
#           folder missing, each named
#   exit 2  the call was wrong, or git cannot list the repository's files
#
# A frontend is the nearest folder holding a package.json above an embedded folder, inside the module of the
# Go file embedding it. Go files under a testdata or vendor directory are left out.
#
# Why this exists. A Go app that serves its own frontend embeds the folder its frontend build writes, which a
# commit leaves out, so the template builds it the way the frontend's package.json says before any Go step.
set -uo pipefail

# The Node major a frontend that declares no Node version builds with, the newest long-term support line.
readonly DEFAULT_NODE_MAJOR=24

usage() {
  echo "Usage: embedded-frontends.sh list|build <repository>" >&2
  exit 2
}

# embed_patterns prints each pattern a //go:embed line names, one per line, quoted or not.
embed_patterns() {
  local rest="$1" pattern
  while :; do
    rest="${rest#"${rest%%[![:space:]]*}"}"
    [ -n "$rest" ] || return 0
    case "$rest" in
      \"*\"* | \`*\`*)
        local quote="${rest:0:1}"
        rest="${rest:1}"
        pattern="${rest%%"$quote"*}"
        rest="${rest#*"$quote"}"
        ;;
      *)
        pattern="${rest%%[[:space:]]*}"
        rest="${rest#"$pattern"}"
        ;;
    esac
    printf '%s\n' "$pattern"
  done
}

# literal_prefix prints a pattern's folders up to the first one holding a glob character, without its all: mark.
literal_prefix() {
  local segments segment prefix=""
  IFS=/ read -ra segments <<<"${1#all:}"
  for segment in "${segments[@]}"; do
    case "$segment" in *[*?[\\]*) break ;; esac
    prefix="${prefix:+$prefix/}$segment"
  done
  printf '%s\n' "$prefix"
}

join_path() {
  if [ "$1" = . ]; then printf '%s\n' "$2"; else printf '%s/%s\n' "$1" "$2"; fi
}

parent() {
  local dir
  dir=$(dirname "$1")
  printf '%s\n' "$dir"
}

# module_of prints the folder of the innermost module holding a file, or nothing when no module holds it.
module_of() {
  local file="$1" module best=""
  while IFS= read -r module; do
    [ -n "$module" ] || continue
    [ "$module" = . ] || [[ "$file" == "$module"/* ]] || continue
    if [ -z "$best" ] || [ "${#module}" -gt "${#best}" ]; then best="$module"; fi
  done <<<"$MODULES"
  printf '%s\n' "$best"
}

# frontend_of prints the nearest folder above an embedded folder holding a package.json, inside its module.
frontend_of() {
  local dir module="$2"
  dir=$(parent "$1")
  while :; do
    if [ -f "$REPO/$(join_path "$dir" package.json)" ]; then
      printf '%s\n' "$dir"
      return 0
    fi
    [ "$dir" != "$module" ] && [ "$dir" != . ] || return 0
    dir=$(parent "$dir")
  done
}

# find_embeds fills EMBEDS with one "frontend<TAB>embedded folder<TAB>Go file" line per missing embedded folder
# a frontend builds, and FRONTENDS with each frontend once, in the order the Go files name them.
find_embeds() {
  local files hits file line pattern prefix wanted module frontend
  if ! files=$(git -C "$REPO" ls-files); then
    echo "ERROR: git cannot list the tracked files of $REPO" >&2
    exit 2
  fi
  MODULES=$(grep -E '(^|/)go\.mod$' <<<"$files" | grep -Ev '(^|/)(testdata|vendor)/' | xargs -r -n 1 dirname) || true
  hits=$(git -C "$REPO" grep --full-name -I -E '^[[:space:]]*//go:embed[[:space:]]' -- '*.go')
  case $? in 0 | 1) ;; *) echo "ERROR: git cannot search the Go files of $REPO" >&2; exit 2 ;; esac
  EMBEDS="" FRONTENDS=""
  while IFS= read -r line; do
    [ -n "$line" ] || continue
    file="${line%%:*}"
    [[ "/$file" != */testdata/* && "/$file" != */vendor/* ]] || continue
    module=$(module_of "$file")
    [ -n "$module" ] || continue
    while IFS= read -r pattern; do
      prefix=$(literal_prefix "$pattern")
      [ -n "$prefix" ] || continue
      wanted=$(join_path "$(parent "$file")" "$prefix")
      [ ! -e "$REPO/$wanted" ] || continue
      frontend=$(frontend_of "$wanted" "$module")
      if [ -z "$frontend" ]; then
        echo "$file embeds $wanted, which the tree lacks and no package.json in its module builds" >&2
        continue
      fi
      EMBEDS+="$frontend"$'\t'"$wanted"$'\t'"$file"$'\n'
      grep -qxF -- "$frontend" <<<"$FRONTENDS" || FRONTENDS+="$frontend"$'\n'
    done < <(embed_patterns "${line#*//go:embed}")
  done <<<"$hits"
}

declares_node() {
  jq -e '(.volta.node // .engines.node // null) != null or ([.devEngines.runtime // empty] | flatten | any(.name == "node"))' \
    "$REPO/$1" >/dev/null 2>&1
}

# node_version_file prints the file naming the frontend's Node, searched as setup-node's callers search it.
node_version_file() {
  local frontend="$1" candidate
  for candidate in "$(join_path "$frontend" .nvmrc)" "$(join_path "$frontend" .node-version)" .nvmrc .node-version; do
    if [ -f "$REPO/$candidate" ]; then
      printf '%s\n' "$candidate"
      return 0
    fi
  done
  candidate=$(join_path "$frontend" package.json)
  if declares_node "$candidate"; then printf '%s\n' "$candidate"; fi
}

list() {
  local first file version
  printf '%s' "$FRONTENDS"
  [ -n "${GITHUB_OUTPUT:-}" ] || return 0
  if [ -z "$FRONTENDS" ]; then
    echo "found=false" >>"$GITHUB_OUTPUT"
    return 0
  fi
  first="${FRONTENDS%%$'\n'*}"
  file=$(node_version_file "$first")
  version=""
  [ -n "$file" ] || version="$DEFAULT_NODE_MAJOR"
  printf 'found=true\nnode-version-file=%s\nnode-version=%s\n' "$file" "$version" >>"$GITHUB_OUTPUT"
}

# embedded_by prints each "embedded folder<TAB>Go file" pair a frontend builds.
embedded_by() {
  local frontend wanted file
  while IFS=$'\t' read -r frontend wanted file; do
    [ "$frontend" != "$1" ] || printf '%s\t%s\n' "$wanted" "$file"
  done <<<"${EMBEDS%$'\n'}"
}

build_one() {
  local frontend="$1" dir="$REPO/$1" manifest wanted file missing=0
  manifest=$(join_path "$frontend" package.json)
  if ! jq -e '.scripts.build | type == "string"' "$REPO/$manifest" >/dev/null 2>&1; then
    echo "FAIL: $manifest has no build script, so it cannot build what the Go code embeds:"
    embedded_by "$frontend" | while IFS=$'\t' read -r wanted file; do echo "  $wanted, embedded by $file"; done
    return 1
  fi
  echo "Building the frontend in $frontend"
  if [ -f "$dir/package-lock.json" ] || [ -f "$dir/npm-shrinkwrap.json" ]; then
    (cd "$dir" && npm ci) || { echo "FAIL: npm ci failed in $frontend"; return 1; }
  else
    (cd "$dir" && npm install) || { echo "FAIL: npm install failed in $frontend"; return 1; }
  fi
  (cd "$dir" && npm run build) || { echo "FAIL: the build script of $manifest failed"; return 1; }
  while IFS=$'\t' read -r wanted file; do
    if [ ! -e "$REPO/$wanted" ]; then
      echo "FAIL: $wanted, embedded by $file, is still missing after the frontend in $frontend built"
      missing=1
    fi
  done < <(embedded_by "$frontend")
  return "$missing"
}

build() {
  local frontend status=0
  while IFS= read -r frontend; do
    [ -n "$frontend" ] || continue
    build_one "$frontend" || status=1
  done <<<"$FRONTENDS"
  return "$status"
}

main() {
  [ "$#" -eq 2 ] || usage
  case "$1" in list | build) ;; *) usage ;; esac
  REPO="$2"
  find_embeds
  "$1"
}

main "$@"
