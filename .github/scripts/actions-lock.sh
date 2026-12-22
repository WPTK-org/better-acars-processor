#!/usr/bin/env bash
# Downloads the pinned gh-actions-lock release, checks its SHA-256 and runs it
# with the given arguments. A tag or a release asset can be replaced, so only
# the digest is trusted. To upgrade, change the version and the digest together.
set -euo pipefail

version=v0.5.1
sha256=94009f287cfcc046ff371824824c203a8a44c981ca2dac344052744897c29c3a

bin="$(mktemp -d)/gh-actions-lock"
curl -fsSL --proto '=https' --proto-redir '=https' -o "$bin" \
  "https://github.com/github/gh-actions-lock/releases/download/$version/linux-amd64"
echo "$sha256  $bin" | sha256sum --check --strict -
chmod +x "$bin"
exec "$bin" "$@"
