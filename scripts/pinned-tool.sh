#!/usr/bin/env bash
# pinned-tool.sh — fetch a tool's linux x64 release once into the user cache,
# and check the binary's sha256 on every use.
#
# Usage: source this file, then
#   bin=$(pinned_tool <name> <version> <tar.gz url> <member> <sha256>)
# prints the path of a binary whose sha256 matched, and
#   ref=$(pinned_tool_from <pin file> <name>)
# does the same for the tool a pin file such as security/tools.pin lists, or
# prints an image pin as its reference named by digest.
#
# Why this exists. Every script that runs a pinned tool refuses it unless its
# checksum matches, and the fetch and the check are the same for all of them.

pinned_tool() {
  local name="$1" version="$2" url="$3" member="$4" sha256="$5"
  local bin="${XDG_CACHE_HOME:-$HOME/.cache}/block-kit/$name-$version/$name"
  if [ "$(uname -sm)" != "Linux x86_64" ]; then
    echo "pinned-tool: $name $version is pinned for Linux x86_64, and this is $(uname -sm)" >&2
    return 1
  fi
  if ! sha256_matches "$bin" "$sha256"; then
    fetch_member "$url" "$member" "$bin" "$sha256" || return 1
  fi
  printf '%s\n' "$bin"
}

sha256_matches() {
  [ -f "$1" ] && printf '%s  %s\n' "$2" "$1" | sha256sum --check --status -
}

# fetch_member moves the archive member into place only once its sha256 matched, so the cache never holds an unchecked binary.
fetch_member() {
  local url="$1" member="$2" bin="$3" sha256="$4" work status=0
  mkdir -p "$(dirname "$bin")" || return 1
  work=$(mktemp -d "$(dirname "$bin")/fetch.XXXXXX") || return 1
  if extract_checked "$url" "$member" "$work" "$sha256"; then
    mv -f "$work/$member" "$bin" || status=1
  else
    status=1
  fi
  rm -rf "$work"
  return "$status"
}

extract_checked() {
  local url="$1" member="$2" work="$3" sha256="$4"
  if ! curl -fsSL "$url" -o "$work/archive.tar.gz" || ! tar -xzf "$work/archive.tar.gz" -C "$work" "$member"; then
    echo "pinned-tool: could not fetch $member from $url" >&2
    return 1
  fi
  if ! sha256_matches "$work/$member" "$sha256"; then
    echo "pinned-tool: $member from $url does not match sha256 $sha256, so it is not run" >&2
    return 1
  fi
  chmod +x "$work/$member"
}

# pinned_tool_from reads one "name version kind url member sha256" line, where kind is tar, bin, image or gomod.
pinned_tool_from() {
  local file="$1" want="$2" name="" version kind url member sha256 bin
  read -r name version kind url member sha256 < <(awk -v n="$want" '$1 == n && NF == 6 { print; exit }' "$file")
  if [ -z "$name" ]; then
    echo "pinned-tool: $file pins no $want" >&2
    return 1
  fi
  bin="${XDG_CACHE_HOME:-$HOME/.cache}/block-kit/$name-$version/$name"
  case "$kind" in
    tar) pinned_tool "$name" "$version" "$url" "$member" "$sha256" ;;
    bin) pinned_binary "$url" "$bin" "$sha256" ;;
    image) printf '%s@sha256:%s\n' "$url" "$sha256" ;;
    gomod) pinned_module "$name" "$version" "$url" "$bin" "$sha256" ;;
    *)
      echo "pinned-tool: $want has kind $kind, which is none of tar, bin, image and gomod" >&2
      return 1
      ;;
  esac
}

pinned_binary() {
  local url="$1" bin="$2" sha256="$3" work status=0
  if ! sha256_matches "$bin" "$sha256"; then
    mkdir -p "$(dirname "$bin")" || return 1
    work=$(mktemp -d "$(dirname "$bin")/fetch.XXXXXX") || return 1
    if ! curl -fsSL "$url" -o "$work/bin"; then
      echo "pinned-tool: could not fetch $url" >&2
      status=1
    elif ! sha256_matches "$work/bin" "$sha256"; then
      echo "pinned-tool: $url does not match sha256 $sha256, so it is not run" >&2
      status=1
    else
      chmod +x "$work/bin" && mv -f "$work/bin" "$bin" || status=1
    fi
    rm -rf "$work"
    [ "$status" -eq 0 ] || return 1
  fi
  printf '%s\n' "$bin"
}

# pinned_module builds a Go command only once its module's go.sum hash matches the pin, and records the pin
# beside the binary, since the binary's own hash differs with the Go release that built it.
pinned_module() {
  local name="$1" version="$2" module="$3" bin="$4" sha256="$5" sum
  if [ -x "$bin" ] && [ "$(cat "$bin.sum" 2>/dev/null)" = "$sha256" ]; then
    printf '%s\n' "$bin"
    return 0
  fi
  if ! sum=$(go mod download -json "$module@v$version" | jq -er .Sum); then
    echo "pinned-tool: could not fetch $module@v$version" >&2
    return 1
  fi
  if [ "$(printf '%s' "${sum#h1:}" | base64 -d | od -An -tx1 | tr -d ' \n')" != "$sha256" ]; then
    echo "pinned-tool: $module@v$version has $sum, which does not match sha256 $sha256, so it is not run" >&2
    return 1
  fi
  mkdir -p "$(dirname "$bin")" || return 1
  if ! GOBIN="$(dirname "$bin")" go install "$module/cmd/$name@v$version"; then
    echo "pinned-tool: could not build $module/cmd/$name@v$version" >&2
    return 1
  fi
  printf '%s\n' "$sha256" > "$bin.sum"
  printf '%s\n' "$bin"
}
