package obs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validManifest = `<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="app.nekomata.core">
    <uses-permission android:name="android.permission.INTERNET"/>
    <uses-permission android:name="android.permission.FOREGROUND_SERVICE"/>
    <uses-permission android:name="android.permission.FOREGROUND_SERVICE_DATA_SYNC"/>
    <uses-permission android:name="android.permission.POST_NOTIFICATIONS"/>
    <uses-permission android:name="android.permission.REQUEST_IGNORE_BATTERY_OPTIMIZATIONS"/>
    <application android:label="nekomata" android:extractNativeLibs="true">
        <service android:name=".CoreService" android:exported="false" android:foregroundServiceType="dataSync"/>
    </application>
</manifest>
`

const validGradle = `android {
    namespace = "app.nekomata.core"
    defaultConfig {
        applicationId = "app.nekomata.core"
    }
}
`

func writeAndroidFixture(t *testing.T, manifest, gradle, pubspec string, libs map[string][]byte) string {
	t.Helper()
	root := t.TempDir()
	ad := filepath.Join(root, "android", "app", "src", "main")
	if err := os.MkdirAll(filepath.Join(ad, "jniLibs", "arm64-v8a"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ad, "AndroidManifest.xml"), []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "android", "app"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "android", "app", "build.gradle.kts"), []byte(gradle), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pubspec.yaml"), []byte(pubspec), 0644); err != nil {
		t.Fatal(err)
	}
	for abi, body := range libs {
		dir := filepath.Join(ad, "jniLibs", abi)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if body != nil {
			if err := os.WriteFile(filepath.Join(dir, "libnekomata.so"), body, 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return filepath.Join(root, "android")
}

func elfLib() []byte { return append([]byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0}, make([]byte, 64)...) }

func statusOf(checks []DoctorCheck, name string) (string, bool) {
	for _, c := range checks {
		if c.Name == name {
			return c.Status, true
		}
	}
	return "", false
}

func TestAndroidDoctorValid(t *testing.T) {
	dir := writeAndroidFixture(t, validManifest, validGradle, "version: 0.3.0+1\n",
		map[string][]byte{"arm64-v8a": elfLib()})
	got := AndroidDoctor(dir, "0.3.0")
	for _, c := range got {
		if c.Status == "warn" || c.Status == "fail" {
			t.Fatalf("valid project must not warn/fail: %+v", c)
		}
	}
	if s, _ := statusOf(got, "android-version"); s != "ok" {
		t.Fatalf("version must align: %+v", got)
	}
}

func TestAndroidDoctorFlags(t *testing.T) {
	// Missing extractNativeLibs -> warn.
	noExtract := strings.Replace(validManifest, ` android:extractNativeLibs="true"`, "", 1)
	dir := writeAndroidFixture(t, noExtract, validGradle, "version: 0.3.0+1\n", map[string][]byte{"arm64-v8a": elfLib()})
	if s, _ := statusOf(AndroidDoctor(dir, "0.3.0"), "android-extract"); s != "warn" {
		t.Fatalf("extractNativeLibs missing must warn, got %s", s)
	}
	// Placeholder applicationId -> warn.
	gradle := strings.ReplaceAll(validGradle, "app.nekomata.core", "com.example.nekomata")
	manifest := strings.ReplaceAll(validManifest, "app.nekomata.core", "com.example.nekomata")
	dir = writeAndroidFixture(t, manifest, gradle, "version: 0.3.0+1\n", map[string][]byte{"arm64-v8a": elfLib()})
	if s, _ := statusOf(AndroidDoctor(dir, "0.3.0"), "android-application-id"); s != "warn" {
		t.Fatalf("placeholder id must warn, got %s", s)
	}
	// Missing .so -> warn; zero-byte -> fail; non-ELF -> fail.
	dir = writeAndroidFixture(t, validManifest, validGradle, "version: 0.3.0+1\n", map[string][]byte{"arm64-v8a": nil})
	if s, _ := statusOf(AndroidDoctor(dir, "0.3.0"), "android-jnilibs-arm64-v8a"); s != "warn" {
		t.Fatalf("missing .so must warn, got %s", s)
	}
	dir = writeAndroidFixture(t, validManifest, validGradle, "version: 0.3.0+1\n", map[string][]byte{"arm64-v8a": {}})
	if s, _ := statusOf(AndroidDoctor(dir, "0.3.0"), "android-jnilibs-arm64-v8a"); s != "fail" {
		t.Fatalf("empty .so must fail, got %s", s)
	}
	dir = writeAndroidFixture(t, validManifest, validGradle, "version: 0.3.0+1\n", map[string][]byte{"arm64-v8a": []byte("MZ fake dll")})
	if s, _ := statusOf(AndroidDoctor(dir, "0.3.0"), "android-jnilibs-arm64-v8a"); s != "fail" {
		t.Fatalf("non-ELF .so must fail, got %s", s)
	}
	// Version drift -> warn; foreground service absent -> info, never fail.
	dir = writeAndroidFixture(t, validManifest, validGradle, "version: 1.0.0+1\n", map[string][]byte{"arm64-v8a": elfLib()})
	if s, _ := statusOf(AndroidDoctor(dir, "0.3.0"), "android-version"); s != "warn" {
		t.Fatalf("drift must warn, got %s", s)
	}
	noSvc := strings.Replace(validManifest, "        <service android:name=\".CoreService\" android:exported=\"false\" android:foregroundServiceType=\"dataSync\"/>\n", "", 1)
	dir = writeAndroidFixture(t, noSvc, validGradle, "version: 0.3.0+1\n", map[string][]byte{"arm64-v8a": elfLib()})
	got := AndroidDoctor(dir, "0.3.0")
	if s, _ := statusOf(got, "android-foreground-service"); s != "info" {
		t.Fatalf("absent service must be info, got %+v", got)
	}
	if s, _ := statusOf(got, "android-foreground-service-type"); s != "info" {
		t.Fatalf("absent service type must be info, got %+v", got)
	}
	for _, c := range got {
		if c.Status == "fail" {
			t.Fatalf("absent service must not fail: %+v", c)
		}
	}
	// Service without type -> warn; missing notification/data-sync perms -> warn.
	noType := strings.Replace(validManifest, ` android:foregroundServiceType="dataSync"`, "", 1)
	dir = writeAndroidFixture(t, noType, validGradle, "version: 0.3.0+1\n", map[string][]byte{"arm64-v8a": elfLib()})
	if s, _ := statusOf(AndroidDoctor(dir, "0.3.0"), "android-foreground-service-type"); s != "warn" {
		t.Fatalf("missing service type must warn, got %s", s)
	}
	noNotif := strings.Replace(validManifest, "    <uses-permission android:name=\"android.permission.POST_NOTIFICATIONS\"/>\n", "", 1)
	dir = writeAndroidFixture(t, noNotif, validGradle, "version: 0.3.0+1\n", map[string][]byte{"arm64-v8a": elfLib()})
	if s, _ := statusOf(AndroidDoctor(dir, "0.3.0"), "android-permission-notifications"); s != "warn" {
		t.Fatalf("missing POST_NOTIFICATIONS must warn, got %s", s)
	}
	noDataSync := strings.Replace(validManifest, "    <uses-permission android:name=\"android.permission.FOREGROUND_SERVICE_DATA_SYNC\"/>\n", "", 1)
	dir = writeAndroidFixture(t, noDataSync, validGradle, "version: 0.3.0+1\n", map[string][]byte{"arm64-v8a": elfLib()})
	if s, _ := statusOf(AndroidDoctor(dir, "0.3.0"), "android-permission-foreground-data-sync"); s != "warn" {
		t.Fatalf("missing DATA_SYNC perm must warn, got %s", s)
	}
	// Battery exemption permission missing -> warn; guidance is always info.
	noBatt := strings.Replace(validManifest, "    <uses-permission android:name=\"android.permission.REQUEST_IGNORE_BATTERY_OPTIMIZATIONS\"/>\n", "", 1)
	dir = writeAndroidFixture(t, noBatt, validGradle, "version: 0.3.0+1\n", map[string][]byte{"arm64-v8a": elfLib()})
	if s, _ := statusOf(AndroidDoctor(dir, "0.3.0"), "android-permission-battery-optimizations"); s != "warn" {
		t.Fatalf("missing battery perm must warn, got %s", s)
	}
	dir = writeAndroidFixture(t, validManifest, validGradle, "version: 0.3.0+1\n", map[string][]byte{"arm64-v8a": elfLib()})
	got = AndroidDoctor(dir, "0.3.0")
	if s, _ := statusOf(got, "android-permission-battery-optimizations"); s != "ok" {
		t.Fatalf("declared battery perm must be ok, got %+v", got)
	}
	if s, ok := statusOf(got, "android-battery"); s != "info" || !ok {
		t.Fatalf("battery guidance must be info, got %+v", got)
	}
	found := false
	for _, c := range got {
		if c.Name == "android-battery" &&
			strings.Contains(c.Detail, "ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS") &&
			strings.Contains(c.Detail, "Unrestricted") {
			found = true
		}
	}
	if !found {
		t.Fatalf("battery guidance must name the intent and the Settings path: %+v", got)
	}
	// Service must be private: exported=false required, true/missing warns.
	exportedTrue := strings.Replace(validManifest, `android:exported="false"`, `android:exported="true"`, 1)
	dir = writeAndroidFixture(t, exportedTrue, validGradle, "version: 0.3.0+1\n", map[string][]byte{"arm64-v8a": elfLib()})
	if s, _ := statusOf(AndroidDoctor(dir, "0.3.0"), "android-service-exported"); s != "warn" {
		t.Fatalf("exported=true must warn, got %s", s)
	}
	noExported := strings.Replace(validManifest, ` android:exported="false"`, "", 1)
	dir = writeAndroidFixture(t, noExported, validGradle, "version: 0.3.0+1\n", map[string][]byte{"arm64-v8a": elfLib()})
	if s, _ := statusOf(AndroidDoctor(dir, "0.3.0"), "android-service-exported"); s != "warn" {
		t.Fatalf("missing exported must warn, got %s", s)
	}
	// Tracked docs in jniLibs are ignored; truly unexpected files still info.
	dir = writeAndroidFixture(t, validManifest, validGradle, "version: 0.3.0+1\n", map[string][]byte{"arm64-v8a": elfLib()})
	if err := os.WriteFile(filepath.Join(dir, "app", "src", "main", "jniLibs", "README.md"), []byte("# jniLibs\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, c := range AndroidDoctor(dir, "0.3.0") {
		if c.Name == "android-jnilibs" && c.Status == "info" && strings.Contains(c.Detail, "README.md") {
			t.Fatalf("README.md must be ignored, got %+v", c)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "app", "src", "main", "jniLibs", "notes.txt"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if s, _ := statusOf(AndroidDoctor(dir, "0.3.0"), "android-jnilibs"); s != "info" {
		t.Fatalf("unexpected non-md file must be info, got %s", s)
	}
	// Missing manifest -> fail.
	dir = writeAndroidFixture(t, validManifest, validGradle, "version: 0.3.0+1\n", map[string][]byte{"arm64-v8a": elfLib()})
	_ = os.Remove(filepath.Join(dir, "app", "src", "main", "AndroidManifest.xml"))
	got = AndroidDoctor(dir, "0.3.0")
	if s, _ := statusOf(got, "android-manifest"); s != "fail" {
		t.Fatalf("missing manifest must fail: %+v", got)
	}
	// Malformed manifest -> fail.
	dir = writeAndroidFixture(t, validManifest, validGradle, "version: 0.3.0+1\n", map[string][]byte{"arm64-v8a": elfLib()})
	_ = os.WriteFile(filepath.Join(dir, "app", "src", "main", "AndroidManifest.xml"), []byte("<manifest><oops"), 0644)
	got = AndroidDoctor(dir, "0.3.0")
	if s, _ := statusOf(got, "android-manifest"); s != "fail" {
		t.Fatalf("malformed manifest must fail: %+v", got)
	}
}

func TestNormVersion(t *testing.T) {
	for in, want := range map[string]string{
		"1.0.0+1": "1.0", "0.3.0": "0.3", "v2.5": "2.5", "10.20.30+99": "10.20",
		"": "", "abc": "", "1": "", "1.x": "",
	} {
		if got := normVersion(in); got != want {
			t.Fatalf("normVersion(%q)=%q want %q", in, got, want)
		}
	}
}
