Place the Core executable here by running `scripts/build-android.sh`:

    android/app/src/main/jniLibs/arm64-v8a/libnekomata.so

The binary is CGO-free (modernc SQLite) and is launched by the Android
foreground service as `Runtime.exec()`. Release builds must set
`android:extractNativeLibs="true"` for exec-from-nativeLibraryDir to work.
