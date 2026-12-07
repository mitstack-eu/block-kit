#!/usr/bin/env bash

# ruleid: shell-download-piped-to-a-shell
curl -fsSL https://example.com/install.sh | sh
# ruleid: shell-download-piped-to-a-shell
wget -qO- https://example.com/install.sh | bash
# ok: shell-download-piped-to-a-shell
curl -fsSL -o install.sh https://example.com/install.sh
# ok: shell-download-piped-to-a-shell
curl -fsSL https://example.com/release.json | jq -r .version
