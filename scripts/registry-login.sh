#!/usr/bin/env bash
# registry-login.sh logs the pinned crane, and so cosign, in to a registry by one of the template's methods.
#
# Usage: registry-login.sh <registry> <github-packages|ecr>
#
#   exit 0  logged in
#   exit 1  the login failed
#   exit 2  the method is not one the template lists
#
# Why this exists. The sign job runs no caller code and pushes only signatures, so it logs in on its own
# with the same short-lived credential the push job used.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

[ "$#" -eq 2 ] || { echo "Usage: registry-login.sh <registry> <github-packages|ecr>" >&2; exit 2; }
known_login "$2" || exit 2
crane=$(template_tool crane) || exit 1
registry_login "$crane" "$1" "$2"
