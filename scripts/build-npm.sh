#!/bin/sh
set -eu

cd "$(dirname "$0")/.."

if ! command -v go >/dev/null 2>&1; then
  echo "go is required to build the npm binaries" >&2
  exit 1
fi

VERSION="$(node -p "require('./package.json').version")"
mkdir -p dist

for target in \
  darwin/arm64 \
  darwin/amd64 \
  linux/arm64 \
  linux/amd64
do
  os="${target%/*}"
  arch="${target#*/}"
  out="dist/sshtui-${os}-${arch}"
  echo "building ${out}"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
    go build -trimpath \
    -ldflags "-s -w -X main.version=${VERSION}" \
    -o "$out" ./cmd/sshtui
  chmod 755 "$out"
done

echo "npm binaries:"
ls -lh dist
