//go:build linux

package sandbox

import (
	"os"
	"runtime"
	"strconv"
	"strings"
)

// Probe detects Landlock availability (kernel >= 5.13 with the LSM enabled).
func Probe() Capability {
	if b, err := os.ReadFile("/sys/kernel/security/lsm"); err == nil {
		if strings.Contains(string(b), "landlock") {
			return CapLandlock
		}
	}
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		ver := strings.TrimSpace(string(b))
		parts := strings.SplitN(ver, ".", 3)
		if len(parts) >= 2 {
			major, _ := strconv.Atoi(parts[0])
			minor, _ := strconv.Atoi(parts[1])
			if major > 5 || (major == 5 && minor >= 13) {
				return CapLandlock
			}
		}
	}
	_ = runtime.GOOS
	return CapNone
}
