#!/usr/bin/env bash
set -euo pipefail
tools=$(mktemp -d)
trap 'rm -rf "$tools"' EXIT
(
  cd "$tools"
  curl -fsSL --retry 3 -o nfpm.tar.gz https://github.com/goreleaser/nfpm/releases/download/v2.49.2/nfpm_2.49.2_Linux_x86_64.tar.gz
  echo '494554fc9105c0bcea5c5e8e6cb9b4ac155ff5b22f27501c9e9e8d8803ca1c15  nfpm.tar.gz' | sha256sum -c -
  tar xzf nfpm.tar.gz nfpm
)
PATH="$tools:$PATH" bash packaging/linux.sh "$1"
