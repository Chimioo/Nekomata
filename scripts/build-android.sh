#!/usr/bin/env sh
# Build the Core executable as libnekomata.so for the Flutter Android app.
# The binary is intentionally not committed; run this before assembling.
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
dst="$root/nekomata/android/app/src/main/jniLibs/arm64-v8a"
mkdir -p "$dst"
(cd "$root" && CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -trimpath -o "$dst/libnekomata.so" ./cmd/nekomata)
echo "built $dst/libnekomata.so"
