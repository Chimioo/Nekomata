#!/usr/bin/env sh
# Headless Core-only cross-build (CGO-free, no UI).
#
# This is the "specially compiled Core" distribution: CLI/serve/exec/relay on
# every supported target. Self-contained app packages (Core + Flutter UI) are
# produced by scripts/build-app.sh instead.
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
out=${OUT:-"$root/dist"}
mkdir -p "$out"
for target in \
  "linux amd64 nekomata-linux-amd64" \
  "linux arm64 nekomata-linux-arm64" \
  "darwin amd64 nekomata-darwin-amd64" \
  "darwin arm64 nekomata-darwin-arm64" \
  "windows amd64 nekomata-windows-amd64.exe" \
  "android arm64 libnekomata.so"
do
  set -- $target
  echo "building $3 ($1/$2)"
  (cd "$root" && CGO_ENABLED=0 GOOS=$1 GOARCH=$2 go build -trimpath -o "$out/$3" ./cmd/nekomata)
done
echo "headless Core-only build done -> $out (no UI; use scripts/build-app.sh for Core+UI)"
