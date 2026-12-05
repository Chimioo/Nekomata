#!/usr/bin/env sh
# Build a self-contained Nekomata app: Flutter UI + bundled Core.
#
# Usage:
#   scripts/build-app.sh                # current desktop platform
#   scripts/build-app.sh windows        # explicit target (must be host OS)
#   scripts/build-app.sh linux
#   scripts/build-app.sh macos
#   scripts/build-app.sh android        # APK with jniLibs/libnekomata.so
#
# The Core-only/headless distributions are built by scripts/build.sh; they
# intentionally do not include any UI.
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
target=${1:-}

if [ -z "$target" ]; then
  case "$(uname -s)" in
    MINGW*|MSYS*|CYGWIN*|Windows_NT) target=windows ;;
    Darwin) target=macos ;;
    Linux) target=linux ;;
    *) echo "unsupported host: $(uname -s); use scripts/build.sh for headless Core" >&2; exit 1 ;;
  esac
fi

arch=${GOARCH:-$(go env GOARCH)}
goarch=$arch
case "$arch" in
  x86_64|amd64) goarch=amd64 ;;
  aarch64|arm64) goarch=arm64 ;;
esac

flutter_arch=$goarch
case "$goarch" in
  amd64) flutter_arch=x64 ;;
esac

stage_core() {
  os_slug=$1
  goos=$2
  ldflags=$3
  name=$4
  assets="$root/nekomata/assets/core/$os_slug"
  mkdir -p "$assets"
  # Never ship a stale core for another platform or architecture.
  find "$root/nekomata/assets/core" -type f ! -name .keep -delete 2>/dev/null || true
  echo "building bundled Core: $goos/$goarch -> $assets/$name"
  (cd "$root" && CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch \
    go build -trimpath -ldflags "$ldflags" -o "$assets/$name" ./cmd/nekomata)
}

case "$target" in
  windows)
    stage_core windows windows "-H=windowsgui" nekomata_core.exe
    (cd "$root/nekomata" && flutter pub get && flutter build windows --release)
    src="$root/nekomata/build/windows/$flutter_arch/runner/Release"
    dest="$root/dist/nekomata-windows-$goarch"
    rm -rf "$dest"
    mkdir -p "$dest"
    cp -R "$src"/. "$dest"/
    echo "app (Core+UI) -> $dest"
    ;;
  linux)
    stage_core linux linux "" nekomata_core
    (cd "$root/nekomata" && flutter pub get && flutter build linux --release)
    src="$root/nekomata/build/linux/$flutter_arch/release/bundle"
    dest="$root/dist/nekomata-linux-$goarch"
    rm -rf "$dest"
    mkdir -p "$dest"
    cp -R "$src"/. "$dest"/
    echo "app (Core+UI) -> $dest"
    ;;
  macos|darwin)
    stage_core macos darwin "" nekomata_core
    (cd "$root/nekomata" && flutter pub get && flutter build macos --release)
    src="$root/nekomata/build/macos/Build/Products/Release/nekomata.app"
    dest="$root/dist/nekomata-macos-$goarch.app"
    rm -rf "$dest"
    cp -R "$src" "$dest"
    echo "app (Core+UI) -> $dest"
    ;;
  android)
    # Android cannot ship a bare ELF; CoreService execs
    # nativeLibraryDir/libnekomata.so and the APK carries the Flutter UI.
    "$root/scripts/build-android.sh"
    (cd "$root/nekomata" && flutter pub get && flutter build apk --release)
    # build-android.sh stages arm64-v8a only and the Flutter APK is universal.
    dest="$root/dist/nekomata-android-arm64.apk"
    mkdir -p "$root/dist"
    cp "$root/nekomata/build/app/outputs/flutter-apk/app-release.apk" "$dest"
    echo "app (Core+UI) -> $dest"
    ;;
  *)
    echo "unknown target: $target (want windows|linux|macos|android)" >&2
    exit 2
    ;;
esac

echo "self-contained app done"
