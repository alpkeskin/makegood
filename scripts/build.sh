#!/bin/sh
# Builds every release into dist/. Usage: scripts/build.sh v0.1.0
set -eu
version=${1:?usage: scripts/build.sh VERSION}
rm -rf dist
mkdir dist
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
  os=${target%/*} arch=${target#*/}
  dir=dist/makegood_${version}_${os}_${arch}
  bin=makegood
  [ "$os" = windows ] && bin=makegood.exe
  mkdir "$dir"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
    -ldflags "-s -w -X github.com/alpkeskin/makegood/internal/cli.Version=$version" -o "$dir/$bin" ./cmd/makegood
  cp LICENSE README.md "$dir/"
  tar -C dist -czf "$dir.tar.gz" "$(basename "$dir")"
  rm -r "$dir"
done
cd dist
if command -v sha256sum >/dev/null; then sha256sum *.tar.gz; else shasum -a 256 *.tar.gz; fi > checksums.txt
