#!/usr/bin/env bash
# embedded-frontends.sh finds each frontend whose built folder a Go package embeds and the tree lacks, and
# builds it, so the Go build and tests that follow find what they embed.
#
# Usage: embedded-frontends.sh list <repository>
#        embedded-frontends.sh build <repository>
#
#   list   prints each frontend's folder from the repository's root, one per line, and appends to
#          GITHUB_OUTPUT, when set, found=true or found=false and, when one is found, the Node the first
#          frontend the Go files name declares as node-version-file=<path>, or else the kit's default as
#          node-version=<major>
#   build  installs each frontend's packages, with npm ci from a lockfile or npm install without one, runs
#          its build script, and checks that every folder the Go code embeds from it now holds a file
#
#   exit 0  every frontend was listed, or built with each embedded folder in place
#   exit 1  a frontend's package.json is not valid JSON or has no build script, its install or build failed,
#           or its build left an embedded folder without a file, each named
#   exit 2  the call was wrong, jq is missing, or git cannot list the repository's files
#
# A frontend is the nearest folder holding a package.json above an embedded folder, inside the module of the
# Go file embedding it. Go files under a testdata or vendor directory are left out. A folder holding only
# files whose path starts a part with . or _, such as a placeholder .gitkeep, counts as lacking, since
# go:embed leaves those files out of a folder.
#
# Why this exists. A Go app that serves its own frontend embeds the folder its frontend build writes, which a
# commit leaves out as build output, so the template builds it the way the frontend's package.json says
# before the Go build reads it.
set -uo pipefail

# The Node major a frontend that declares no Node version builds with.
readonly DEFAULT_NODE_MAJOR=24

usage() {
  echo "Usage: embedded-frontends.sh list|build <repository>" >&2
  exit 2
}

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

# holds_embeddable succeeds for a file, or for a folder holding a file go:embed would take from it.
holds_embeddable() {
  local path="$REPO/$1" found
  [ ! -f "$path" ] || return 0
  [ -d "$path" ] || return 1
  found=$(cd "$path" && find . -mindepth 1 -type f ! -path '*/.*' ! -path '*/_*' -print -quit)
  [ -n "$found" ]
}

# module_of prints the folder of the innermost module holding a file, or nothing when no module holds it.
module_of() {
  local file="$1" module best=""
  for module in "${MODULES[@]}"; do
    [ "$module" = . ] || [[ "$file" == "$module"/* ]] || continue
    if [ -z "$best" ] || [ "${#module}" -gt "${#best}" ]; then best="$module"; fi
  done
  printf '%s\n' "$best"
}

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

# list_tracked fills MODULES with each module's folder and GO_FILES with each Go file, outside testdata and vendor.
list_tracked() {
  local listing path
  # -z keeps a path holding a quote or a non-ASCII byte as it is, where git would otherwise quote it.
  if ! listing=$(git -C "$REPO" ls-files -z | tr '\0' '\n'); then
    echo "ERROR: git cannot list the tracked files of $REPO" >&2
    exit 2
  fi
  MODULES=() GO_FILES=()
  while IFS= read -r path; do
    [[ -n "$path" && "/$path" != */testdata/* && "/$path" != */vendor/* ]] || continue
    case "$path" in
      go.mod) MODULES+=(.) ;;
      */go.mod) MODULES+=("${path%/go.mod}") ;;
      *.go) GO_FILES+=("$path") ;;
    esac
  done <<<"$listing"
}

# directives prints the //go:embed lines of a Go file, and fails when grep cannot read it.
directives() {
  grep -E '^[[:space:]]*//go:embed[[:space:]]' "$REPO/$1"
  [ "$?" -le 1 ]
}

# find_embeds fills EMBEDS with one "frontend<TAB>embedded folder<TAB>Go file" line per lacking embedded folder
# a frontend builds, and FRONTENDS with each frontend once, in the order the Go files name them.
find_embeds() {
  local file lines line pattern prefix wanted module frontend
  list_tracked
  EMBEDS="" FRONTENDS=""
  for file in "${GO_FILES[@]}"; do
    if ! lines=$(directives "$file"); then
      echo "ERROR: $file cannot be read" >&2
      exit 2
    fi
    [ -n "$lines" ] || continue
    module=$(module_of "$file")
    [ -n "$module" ] || continue
    while IFS= read -r line; do
      while IFS= read -r pattern; do
        prefix=$(literal_prefix "$pattern")
        if [ -z "$prefix" ]; then
          echo "$file embeds $pattern, which names no literal folder, so no frontend is matched to it" >&2
          continue
        fi
        wanted=$(join_path "$(parent "$file")" "$prefix")
        ! holds_embeddable "$wanted" || continue
        frontend=$(frontend_of "$wanted" "$module")
        if [ -z "$frontend" ]; then
          echo "$file embeds $wanted, which the tree lacks and no package.json in its module builds" >&2
          continue
        fi
        EMBEDS+="$frontend"$'\t'"$wanted"$'\t'"$file"$'\n'
        grep -qxF -- "$frontend" <<<"$FRONTENDS" || FRONTENDS+="$frontend"$'\n'
      done < <(embed_patterns "${line#*//go:embed}")
    done <<<"$lines"
  done
}

# readable_manifest fails, naming the frontend's package.json, when jq cannot parse it.
readable_manifest() {
  local manifest
  manifest=$(join_path "$1" package.json)
  if ! jq empty "$REPO/$manifest" >/dev/null 2>&1; then
    echo "FAIL: $manifest is not valid JSON, so the frontend in $1 cannot be built"
    return 1
  fi
}

declares_node() {
  jq -e '((.volta | objects | .node) // (.engines | objects | .node) // null) != null
    or ([.devEngines | objects | .runtime // empty] | flatten | any(.name? == "node"))' "$REPO/$1" >/dev/null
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
  local frontend first file version
  while IFS= read -r frontend; do
    [ -z "$frontend" ] || readable_manifest "$frontend" || return 1
  done <<<"$FRONTENDS"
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

embedded_by() {
  local frontend wanted file
  while IFS=$'\t' read -r frontend wanted file; do
    [ "$frontend" != "$1" ] || printf '%s\t%s\n' "$wanted" "$file"
  done <<<"${EMBEDS%$'\n'}"
}

build_one() {
  local frontend="$1" dir="$REPO/$1" manifest wanted file missing=0
  manifest=$(join_path "$frontend" package.json)
  readable_manifest "$frontend" || return 1
  if ! jq -e '.scripts.build | type == "string"' "$REPO/$manifest" >/dev/null; then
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
    if ! holds_embeddable "$wanted"; then
      echo "FAIL: $wanted, embedded by $file, holds no file go:embed takes after the frontend in $frontend built"
      missing=1
    fi
  done < <(embedded_by "$frontend")
  return "$missing"
}

build() {
  local frontend status=0
  while IFS= read -r frontend; do
    [ -n "$frontend" ] || continue
    build_one "$frontend" </dev/null || status=1
  done <<<"$FRONTENDS"
  return "$status"
}

main() {
  [ "$#" -eq 2 ] || usage
  case "$1" in list | build) ;; *) usage ;; esac
  command -v jq >/dev/null || { echo "ERROR: jq is not on PATH, so no package.json can be read" >&2; exit 2; }
  REPO="$2"
  find_embeds
  "$1"
}

main "$@"
