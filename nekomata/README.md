# Nekomata Flutter UI

This is the Flutter face of Nekomata. Release builds are self-contained: the
app starts the Core that ships with it and connects over loopback NMP, so no
host/port form is shown unless the bundled Core is unavailable.

Build a complete package from the repository root:

```bash
./scripts/build-app.sh          # current desktop platform, output under dist/
./scripts/build-app.sh android  # release APK with jniLibs/libnekomata.so
```

For UI development, stage the host Core first (the script also leaves the
binary in `assets/core/<os>/` for `flutter run`), or point the app at an
external Core:

```bash
./scripts/build-app.sh
cd nekomata && flutter run

# or
NEKOMATA_CORE_BIN=/path/to/nekomata flutter run
```

`scripts/build.sh` in the repository root builds headless Core binaries with no
UI. Data defaults to `~/.nekomata`; `NEKOMATA_SUPPORT_DIR` selects a portable
profile.

iOS/web cannot spawn a bundled executable and therefore use the remote Core
connection screen.
