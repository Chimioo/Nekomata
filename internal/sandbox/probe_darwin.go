//go:build darwin

package sandbox

import "os/exec"

// Probe reports seatbelt when sandbox-exec is present.
func Probe() Capability {
	if _, err := exec.LookPath("sandbox-exec"); err == nil {
		return CapSeatbelt
	}
	return CapNone
}
