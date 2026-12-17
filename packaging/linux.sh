#!/usr/bin/env bash
set -euo pipefail
export VERSION=${1#v}
STAGE=$(mktemp -d)
export STAGE
trap 'rm -rf "$STAGE"' EXIT
mkdir -p dist
for ARCH in amd64 arm64; do
  export ARCH
  for format in deb rpm arch; do
    case "$format" in
      deb) upgrade='apt install ./hoist-VERSION-ARCH.deb' ;;
      rpm) upgrade='dnf upgrade ./hoist-VERSION-ARCH.rpm' ;;
      arch) upgrade='your AUR helper (hoist-bin)' ;;
    esac
    CGO_ENABLED=0 GOOS=linux GOARCH=$ARCH go build -trimpath -ldflags="-X 'main.upgrade=$upgrade'" -o "$STAGE/hoist" ./cmd/hoist
    if [[ $ARCH == amd64 ]]; then
      test "$("$STAGE/hoist" --version)" = "hoist v$VERSION"
      if message=$("$STAGE/hoist" --update --force 2>&1); then exit 1; fi
      [[ $message == *"$upgrade"* ]]
    fi
    if [[ $format == arch ]]; then
      tar -czf "dist/hoist-$VERSION-arch-$ARCH.tar.gz" LICENSE hoist.conf.example -C "$STAGE" hoist
    else
      envsubst < packaging/nfpm.yaml > "$STAGE/nfpm.yaml"
      nfpm package -f "$STAGE/nfpm.yaml" -p "$format" -t "dist/hoist-$VERSION-$ARCH.$format"
    fi
  done
done
sha() { sha256sum "dist/hoist-$VERSION-arch-$1.tar.gz" | cut -d' ' -f1; }
sed -e "s/@VERSION@/$VERSION/" -e "s/@AMD64@/$(sha amd64)/" -e "s/@ARM64@/$(sha arm64)/" packaging/PKGBUILD.in > dist/PKGBUILD
