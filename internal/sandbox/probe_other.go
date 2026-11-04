//go:build !linux && !darwin

package sandbox

// Probe: Windows/Android P1 rely on approvals + path guards.
func Probe() Capability { return CapNone }
