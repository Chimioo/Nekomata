#!/usr/bin/env sh
# Stage the Core executable as libnekomata.so for the Flutter Android app.
# The binary is intentionally not committed. `scripts/build-app.sh android`
# runs this script and then builds the self-contained APK (Core + UI); this
# script alone just stages the Core ELF.
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
dst="$root/nekomata/android/app/src/main/jniLibs/arm64-v8a"
mkdir -p "$dst"
(cd "$root" && CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -trimpath -o "$dst/libnekomata.so" ./cmd/nekomata)
echo "built $dst/libnekomata.so"
