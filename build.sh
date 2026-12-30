#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "$0")"

export CGO_ENABLED=0
go test ./...

# Never update a zip in place: old members (including personal files) may survive.
mkdir -p dist
stage=$(mktemp -d "$PWD/dist/.build.XXXXXXXX")
trap 'rm -f -- "${stage:?}/shiguang" "$stage/Shiguang.exe"; rmdir -- "$stage"' EXIT

build() {
    GOOS=$1 GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags="-s -w" -o "$stage/$2" .
}

build linux shiguang
build windows Shiguang.exe
# Strip local account names and uid/gid metadata from public downloads.
tar --owner=0 --group=0 --numeric-owner --mode='u+rwX,go+rX,go-w' \
    -czf "$stage/shiguang-linux-amd64.tar.gz" LICENSE -C "$stage" shiguang
zip -Xqj "$stage/shiguang-windows-amd64.zip" LICENSE "$stage/Shiguang.exe"
mv -- "$stage/shiguang-linux-amd64.tar.gz" "$stage/shiguang-windows-amd64.zip" dist/
printf 'Built %s\n' dist/shiguang-linux-amd64.tar.gz dist/shiguang-windows-amd64.zip
