#!/bin/sh
# Builds release archives for Linux and macOS (amd64 and arm64) into dist/.
# Usage: scripts/release.sh v0.2.0
set -eu
VERSION=${1:?usage: scripts/release.sh vX.Y.Z}
cd "$(dirname "$0")/.."
rm -rf dist
mkdir -p dist
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
  os=${target%/*}
  arch=${target#*/}
  name="orbyte_${VERSION#v}_${os}_${arch}"
  dir="dist/$name"
  mkdir -p "$dir"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
    -ldflags "-s -w -X github.com/yashsrivastavv/orbyte/internal/daemon.Version=${VERSION#v}" \
    -o "$dir/orbyte" ./cmd/orbyte
  cp README.md LICENSE "$dir/"
  tar -C dist -czf "dist/$name.tar.gz" "$name"
  rm -rf "$dir"
done
(cd dist && sha256sum ./*.tar.gz > SHA256SUMS 2>/dev/null || shasum -a 256 ./*.tar.gz > SHA256SUMS)
ls -l dist
