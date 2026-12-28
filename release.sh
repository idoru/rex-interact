#!/usr/bin/env bash
# Run on Linux with GNU tar. Only the built binary and public docs are packaged.
set -euo pipefail
version=${1:?supply a release tag}
[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]
name=rex-interact
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
cp README.md LICENSE "$stage/"
mkdir -p dist
for os in linux darwin; do
  for arch in amd64 arm64; do
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -mod=readonly -trimpath -buildvcs=false \
      -ldflags="-s -w -X main.version=$version" -o "$stage/$name" .
    tar --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner \
      -C "$stage" -cf - "$name" LICENSE README.md |
      gzip -n > "dist/${name}_${version}_${os}_${arch}.tar.gz"
  done
done
