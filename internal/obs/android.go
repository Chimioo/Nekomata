package obs

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Android preflight for M5 packaging (Plan 16 §3): validates the Flutter
// Android shell without a device or the Android SDK — manifest hardening,
// applicationId sanity, jniLibs ABI layout and app/core version alignment.
// Pure filesystem checks; safe to run anywhere (see AndroidDoctor).
type androidManifest struct {
	Package     string `xml:"package,attr"`
	Permissions []struct {
		Name string `xml:"name,attr"`
	} `xml:"uses-permission"`
	Application struct {
		ExtractNativeLibs string `xml:"extractNativeLibs,attr"`
		Services          []struct {
			Name                  string `xml:"name,attr"`
			Exported              string `xml:"exported,attr"`
			ForegroundServiceType string `xml:"foregroundServiceType,attr"`
		} `xml:"service"`
	} `xml:"application"`
}

var (
	ktsStringField = func(key, body string) string {
		re := regexp.MustCompile(`(?m)^\s*` + key + `\s*=\s*"([^"]+)"`)
		if m := re.FindStringSubmatch(body); m != nil {
			return m[1]
		}
		return ""
	}
	pubspecVersionRe = regexp.MustCompile(`(?m)^version:\s*([^\s#]+)`)
)

// AndroidDoctor validates the Android shell at projectRoot (the directory
// containing app/, i.e. <repo>/nekomata/android). coreVersion is the Go
// binary version (api.BinVersion) the app version aligns with before M5 ship.
// Missing optional pieces warn; a missing or unparsable manifest fails.
func AndroidDoctor(projectRoot, coreVersion string) []DoctorCheck {
	var out []DoctorCheck
	manifestPath := filepath.Join(projectRoot, "app", "src", "main", "AndroidManifest.xml")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return []DoctorCheck{{Name: "android-manifest", Status: "fail", Detail: Redact("manifest unreadable: " + err.Error())}}
	}
	var mf androidManifest
	if err := xml.Unmarshal(raw, &mf); err != nil {
		return []DoctorCheck{{Name: "android-manifest", Status: "fail", Detail: Redact("manifest unparsable: " + err.Error())}}
	}
	out = append(out, DoctorCheck{Name: "android-manifest", Status: "ok", Detail: truncate(manifestPath, 200)})

	// M5 exec launch (Runtime.exec on nativeLibDir/libnekomata.so) requires
	// extractNativeLibs=true (Plan 16 §3, extractNativeLibs=true frozen).
	switch strings.ToLower(strings.TrimSpace(mf.Application.ExtractNativeLibs)) {
	case "true":
		out = append(out, DoctorCheck{Name: "android-extract", Status: "ok", Detail: "extractNativeLibs=true"})
	default:
		out = append(out, DoctorCheck{Name: "android-extract", Status: "warn", Detail: "extractNativeLibs not true (M5 exec launch requires it)"})
	}

	hasPerm := func(suffix string) bool {
		for _, p := range mf.Permissions {
			if p.Name == suffix || strings.HasSuffix(p.Name, "."+suffix) {
				return true
			}
		}
		return false
	}
	if hasPerm("android.permission.INTERNET") {
		out = append(out, DoctorCheck{Name: "android-permission-internet", Status: "ok", Detail: "INTERNET declared"})
	} else {
		out = append(out, DoctorCheck{Name: "android-permission-internet", Status: "warn", Detail: "INTERNET not declared (remote Core needs it)"})
	}
	if hasPerm("android.permission.FOREGROUND_SERVICE") {
		out = append(out, DoctorCheck{Name: "android-permission-foreground", Status: "ok", Detail: "FOREGROUND_SERVICE declared"})
	} else {
		out = append(out, DoctorCheck{Name: "android-permission-foreground", Status: "info", Detail: "not declared (M5 foreground-service shell pending)"})
	}
	if len(mf.Application.Services) > 0 {
		names := make([]string, 0, len(mf.Application.Services))
		for _, s := range mf.Application.Services {
			names = append(names, s.Name)
		}
		out = append(out, DoctorCheck{Name: "android-foreground-service", Status: "ok", Detail: "declared: " + strings.Join(names, ",")})
		hasExportedFalse := false
		for _, s := range mf.Application.Services {
			if strings.TrimSpace(s.Exported) == "false" {
				hasExportedFalse = true
				break
			}
		}
		if hasExportedFalse {
			out = append(out, DoctorCheck{Name: "android-service-exported", Status: "ok", Detail: "service android:exported=false"})
		} else {
			out = append(out, DoctorCheck{Name: "android-service-exported", Status: "warn", Detail: "service should set android:exported=false (private M5 Core entrypoint)"})
		}
		hasType, hasDataSync := false, false
		types := make([]string, 0, len(mf.Application.Services))
		for _, s := range mf.Application.Services {
			t := strings.TrimSpace(s.ForegroundServiceType)
			if t != "" {
				hasType = true
				types = append(types, t)
			}
			if strings.Contains(strings.ToLower(t), "datasync") {
				hasDataSync = true
			}
		}
		if hasType {
			out = append(out, DoctorCheck{Name: "android-foreground-service-type", Status: "ok", Detail: "type: " + strings.Join(types, ",")})
		} else {
			out = append(out, DoctorCheck{Name: "android-foreground-service-type", Status: "warn", Detail: "service missing foregroundServiceType (Android 14+ requires a type; M5 uses dataSync)"})
		}
		if hasPerm("android.permission.POST_NOTIFICATIONS") {
			out = append(out, DoctorCheck{Name: "android-permission-notifications", Status: "ok", Detail: "POST_NOTIFICATIONS declared"})
		} else {
			out = append(out, DoctorCheck{Name: "android-permission-notifications", Status: "warn", Detail: "POST_NOTIFICATIONS not declared (foreground notification needs it on Android 13+)"})
		}
		if hasDataSync {
			if hasPerm("android.permission.FOREGROUND_SERVICE_DATA_SYNC") {
				out = append(out, DoctorCheck{Name: "android-permission-foreground-data-sync", Status: "ok", Detail: "FOREGROUND_SERVICE_DATA_SYNC declared"})
			} else {
				out = append(out, DoctorCheck{Name: "android-permission-foreground-data-sync", Status: "warn", Detail: "dataSync service type without FOREGROUND_SERVICE_DATA_SYNC permission (Android 14+)"})
			}
		}
		// Battery exemption (Plan 16 §3): firing
		// ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS requires the
		// manifest permission; without it the runtime request throws.
		if hasPerm("android.permission.REQUEST_IGNORE_BATTERY_OPTIMIZATIONS") {
			out = append(out, DoctorCheck{Name: "android-permission-battery-optimizations", Status: "ok", Detail: "REQUEST_IGNORE_BATTERY_OPTIMIZATIONS declared"})
		} else {
			out = append(out, DoctorCheck{Name: "android-permission-battery-optimizations", Status: "warn", Detail: "REQUEST_IGNORE_BATTERY_OPTIMIZATIONS not declared (exemption request needs it)"})
		}
		// The grant itself is runtime-only: doctor without a device can only
		// print the operator steps, never verify them.
		out = append(out, DoctorCheck{Name: "android-battery", Status: "info", Detail: "Doze/App Standby stalls the loopback Core: request exemption via ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS with package:<applicationId> URI (or Settings > Apps > Nekomata > Battery > Unrestricted); grant is user-approved at runtime and unverifiable without a device"})
	} else {
		out = append(out, DoctorCheck{Name: "android-foreground-service", Status: "info", Detail: "no <service> declared (M5 foreground-service shell pending)"})
		out = append(out, DoctorCheck{Name: "android-foreground-service-type", Status: "info", Detail: "no <service> declared (M5 shell pending)"})
	}

	// applicationId / namespace sanity (Flutter projects keep both in
	// app/build.gradle.kts; the manifest package attribute is legacy).
	gradlePath := filepath.Join(projectRoot, "app", "build.gradle.kts")
	graw, err := os.ReadFile(gradlePath)
	if err != nil {
		out = append(out, DoctorCheck{Name: "android-application-id", Status: "fail", Detail: Redact("build.gradle.kts unreadable: " + err.Error())})
	} else {
		appID := ktsStringField("applicationId", string(graw))
		ns := ktsStringField("namespace", string(graw))
		switch {
		case appID == "":
			out = append(out, DoctorCheck{Name: "android-application-id", Status: "warn", Detail: "applicationId not found"})
		case strings.HasPrefix(appID, "com.example."):
			out = append(out, DoctorCheck{Name: "android-application-id", Status: "warn", Detail: "placeholder applicationId " + appID + " (change before release)"})
		default:
			out = append(out, DoctorCheck{Name: "android-application-id", Status: "ok", Detail: appID})
		}
		if ns != "" && appID != "" && ns != appID {
			out = append(out, DoctorCheck{Name: "android-namespace", Status: "warn", Detail: "namespace " + ns + " != applicationId " + appID})
		}
		if mf.Package != "" && appID != "" && mf.Package != appID {
			out = append(out, DoctorCheck{Name: "android-package", Status: "warn", Detail: "manifest package " + mf.Package + " != applicationId " + appID})
		}
	}

	out = append(out, checkJNILibs(filepath.Join(projectRoot, "app", "src", "main", "jniLibs"))...)
	out = append(out, checkAppVersion(projectRoot, coreVersion))
	return out
}

var elfMagic = []byte{0x7f, 'E', 'L', 'F'}

// checkJNILibs validates the ABI layout. arm64-v8a/libnekomata.so is
// required (M5); the .so is built by scripts/build-android.sh and intentionally
// not committed, so a missing file warns while a corrupt one fails.
func checkJNILibs(dir string) []DoctorCheck {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []DoctorCheck{{Name: "android-jnilibs", Status: "warn", Detail: "jniLibs absent (run scripts/build-android.sh before assembling)"}}
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() {
			seen[e.Name()] = true
		}
	}
	var out []DoctorCheck
	if !seen["arm64-v8a"] {
		out = append(out, DoctorCheck{Name: "android-jnilibs", Status: "warn", Detail: "missing arm64-v8a ABI dir (M5 target)"})
	}
	for _, e := range entries {
		if !e.IsDir() {
			// Tracked docs (README.md etc.) are not ABI dirs; ignore them so
			// doctor stays clean while still flagging truly unexpected files.
			if strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
				continue
			}
			out = append(out, DoctorCheck{Name: "android-jnilibs", Status: "info", Detail: "unexpected file: " + e.Name()})
			continue
		}
		name := "android-jnilibs-" + e.Name()
		so := filepath.Join(dir, e.Name(), "libnekomata.so")
		fi, err := os.Stat(so)
		if err != nil {
			out = append(out, DoctorCheck{Name: name, Status: "warn", Detail: "libnekomata.so missing (build with scripts/build-android.sh)"})
			continue
		}
		if fi.Size() == 0 {
			out = append(out, DoctorCheck{Name: name, Status: "fail", Detail: "libnekomata.so is empty"})
			continue
		}
		if !hasELFMagic(so) {
			out = append(out, DoctorCheck{Name: name, Status: "fail", Detail: "libnekomata.so is not an ELF binary"})
			continue
		}
		out = append(out, DoctorCheck{Name: name, Status: "ok", Detail: fmt.Sprintf("libnekomata.so %d bytes ELF", fi.Size())})
	}
	return out
}

func hasELFMagic(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 4)
	if _, err := f.Read(head); err != nil {
		return false
	}
	for i := range elfMagic {
		if head[i] != elfMagic[i] {
			return false
		}
	}
	return true
}

// checkAppVersion compares the Flutter app version (pubspec, which feeds
// Gradle versionName) against the Go core version. Schemes are independent
// today, so drift warns rather than fails (align before M5 ship).
func checkAppVersion(projectRoot, coreVersion string) DoctorCheck {
	raw, err := os.ReadFile(filepath.Join(projectRoot, "..", "pubspec.yaml"))
	if err != nil {
		return DoctorCheck{Name: "android-version", Status: "warn", Detail: "pubspec.yaml unreadable, cannot align versions"}
	}
	m := pubspecVersionRe.FindStringSubmatch(string(raw))
	if m == nil {
		return DoctorCheck{Name: "android-version", Status: "warn", Detail: "pubspec version not found"}
	}
	appVer, coreVer := normVersion(m[1]), normVersion(coreVersion)
	if appVer == "" || coreVer == "" {
		return DoctorCheck{Name: "android-version", Status: "warn", Detail: "unparsable version (app " + m[1] + ", core " + coreVersion + ")"}
	}
	if appVer != coreVer {
		return DoctorCheck{Name: "android-version", Status: "warn", Detail: "app " + m[1] + " vs core " + coreVersion + " (align before M5 ship)"}
	}
	return DoctorCheck{Name: "android-version", Status: "ok", Detail: "app " + m[1] + " == core " + coreVersion}
}

// normVersion reduces "1.2.3+4" / "v1.2" to major.minor for alignment.
func normVersion(v string) string {
	v = strings.TrimSpace(strings.TrimPrefix(v, "v"))
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return ""
	}
	for _, p := range parts[:2] {
		if p == "" {
			return ""
		}
		for _, r := range p {
			if r < '0' || r > '9' {
				return ""
			}
		}
	}
	return parts[0] + "." + parts[1]
}
