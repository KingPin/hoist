#!/usr/bin/env bash
set -euo pipefail

# Updaters through v2.2.0 only accept the original command path in Go build info.
src=$(mktemp -d)
trap 'rm -rf "$src"' EXIT
cp -R cmd internal go.mod go.sum "$src/"
out=$PWD/dist
mkdir -p "$out"
cd "$src"
sed -i '1s|/v2$||' go.mod
find cmd internal -name '*.go' -exec sed -i 's|github.com/KingPin/hoist/v2/internal/|github.com/KingPin/hoist/internal/|g' {} +
for os in linux darwin; do
  for arch in amd64 arm64; do
    file="$out/hoist-$os-$arch"
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -o "$file" ./cmd/hoist
    go version -m "$file" | grep -Fqx $'\tpath\tgithub.com/KingPin/hoist/cmd/hoist'
  done
done
