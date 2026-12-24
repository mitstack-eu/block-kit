#!/usr/bin/env bash
# build-provider.sh: compiles an OpenTofu provider from its release commit and packs it for an image's plugin cache.
#
# Usage: PROVIDER_REPOSITORY=<owner>/terraform-provider-<name> PROVIDER_VERSION=<version> PROVIDER_COMMIT=<sha>
#        GO_VERSION=<version> LOCK_FILE=<path> [MODULES="<path>@<version> ..."] [VERSION_VARIABLE=<package>.<variable>]
#        build-provider.sh <work-dir>
#
# .github/workflows/build-provider.yml runs it, on the Go release GO_VERSION
# names. It writes <work-dir>/provider.tar, which holds the provider at its path
# in OpenTofu's plugin cache. It exits 2 on a value of the wrong form. It exits 1
# when the lock file is missing or does not hold the hash of the provider it
# compiled, when the release's tag names another commit, or when a module it was
# told to raise would go down.
#
# It exists for a provider whose registry package fails an image scan on the Go
# or the modules it was built with, which only a new build changes.
set -euo pipefail

if [ "$#" -ne 1 ]; then
  echo "usage: build-provider.sh <work-dir>, with the provider named in the environment" >&2
  exit 2
fi
WORK="$(realpath --canonicalize-missing "$1")"
readonly WORK
readonly MODULE='[A-Za-z0-9][A-Za-z0-9._~/-]*@v[A-Za-z0-9.+-]+'

want_form() {
  if ! [[ "${!1:-}" =~ ^($2)$ ]]; then
    local value="${!1:-}"
    echo "::error::$1 is '${value//$'\n'/%0A}'; want $3"
    exit 2
  fi
}

fetch_source() {
  local commit
  git clone --quiet --depth 1 --branch "v${PROVIDER_VERSION}" "https://github.com/${PROVIDER_REPOSITORY}.git" "$WORK/source"
  commit=$(git -C "$WORK/source" rev-parse HEAD)
  if [ "$commit" != "$PROVIDER_COMMIT" ]; then
    echo "::error::the tag v${PROVIDER_VERSION} of ${PROVIDER_REPOSITORY} is commit ${commit}, and this build wants ${PROVIDER_COMMIT}"
    exit 1
  fi
}

# go get lowers a module the release requires at a newer version, and exits 0.
raise_modules() {
  local modules said
  read -r -a modules <<<"${MODULES:-}"
  if [ "${#modules[@]}" -eq 0 ]; then
    return
  fi
  said="$WORK/go-get.log"
  go get "${modules[@]}" 2>&1 | tee "$said"
  if grep -q '^go: downgraded ' "$said"; then
    echo "::error::MODULES lowers a module that v${PROVIDER_VERSION} of ${PROVIDER_REPOSITORY} requires at a newer version; the log above names it"
    exit 1
  fi
}

compile() (
  local ldflags="-s -w"
  # The runner's own settings would change the provider's bytes, and so its hash.
  export GOOS=linux GOARCH=amd64 GOAMD64=v1 GOFLAGS='' GOEXPERIMENT='' GOENV=off GOFIPS140=off GOWORK=off
  # The module proxy drops a download now and then, and a "|" sends Go on to the source after any error.
  export CGO_ENABLED=0 GOTOOLCHAIN=local GOPROXY='https://proxy.golang.org|direct'
  mkdir -p "$WORK/plugins/$PACKAGE"
  cd "$WORK/source"
  raise_modules
  if [ -n "${VERSION_VARIABLE:-}" ]; then
    ldflags+=" -X '${VERSION_VARIABLE}=${PROVIDER_VERSION}'"
  fi
  # GOGC=50 and -p 3 let a provider as large as hashicorp/aws compile on a runner with 12 GiB of memory.
  # -buildvcs=false keeps a scanner from reading a shallow clone's pseudo-version as an old release.
  GOGC=50 go build -p 3 -mod=readonly -trimpath -buildvcs=false -ldflags="$ldflags" -o "$WORK/plugins/$PACKAGE/$BINARY" .
)

# OpenTofu's h1 hash is the SHA-256 of the package's sha256sum listing.
check_against_the_lock_file() {
  local built
  built="h1:$(cd "$WORK/plugins/$PACKAGE" && sha256sum "$BINARY" | openssl dgst -sha256 -binary | base64)"
  # A hash in a comment vouches for nothing, so only a line that is the hash alone counts.
  if ! tr -d ' \t\r,' <"$LOCK_FILE" | grep -xF "\"${built}\"" >/dev/null; then
    echo "::error::the provider built here has the hash ${built}, which ${LOCK_FILE} does not hold"
    exit 1
  fi
  echo "The provider built here has the hash ${built}, which ${LOCK_FILE} holds."
}

# The archive keeps the binary executable, and its fixed times and owner give
# the same provider the same image digest in every run.
pack() {
  tar --create --file "$WORK/provider.tar" --directory "$WORK/plugins" \
    --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner --mode='u=rwX,go=rX' registry.opentofu.org
}

want_form PROVIDER_REPOSITORY '[A-Za-z0-9-]+/terraform-provider-[A-Za-z0-9-]+' '<owner>/terraform-provider-<name>'
want_form PROVIDER_VERSION '[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?' 'a release such as 1.2.3, without the v of its tag'
want_form PROVIDER_COMMIT '[0-9a-f]{40}' 'the full commit the release tag names'
want_form GO_VERSION '[0-9]+\.[0-9]+\.[0-9]+' 'a full Go release such as 1.27.5, since another one yields other bytes'
want_form MODULES "|${MODULE}( ${MODULE})*" 'modules such as golang.org/x/net@v0.64.0, one space apart'
want_form VERSION_VARIABLE '|[A-Za-z0-9._~/-]+\.[A-Za-z0-9_]+' 'a Go variable such as example.com/provider/version.Version'
if [ ! -f "${LOCK_FILE:-}" ]; then
  echo "::error::there is no lock file at '${LOCK_FILE:-}' to check the provider against"
  exit 1
fi
if grep -qF '/*' "$LOCK_FILE"; then
  echo "::error::${LOCK_FILE} has a block comment, which could hide a hash from tofu that this check accepts; write the comment with # instead"
  exit 1
fi

# OpenTofu looks a provider up in lower case, whatever GitHub shows.
readonly LOWER="${PROVIDER_REPOSITORY,,}"
readonly BINARY="${LOWER#*/}"
readonly PACKAGE="registry.opentofu.org/${LOWER%%/*}/${BINARY#terraform-provider-}/${PROVIDER_VERSION}/linux_amd64"

mkdir -p "$WORK"
fetch_source
compile
check_against_the_lock_file
pack
