package sandbox

// Capability reports the OS enforcement available (Plan 13 S3).
type Capability string

const (
	CapLandlock Capability = "landlock"
	CapSeatbelt Capability = "seatbelt"
	CapNone     Capability = "none"
)

// State is the effective sandbox after the downgrade matrix (Plan 13 S2).
type State struct {
	Mode       string // read-only|workspace-write|full-access
	Capability Capability
	NetDeny    bool
}

// Downgrade applies the capability matrix: full-access+none -> workspace-write+ask,
// auto+none -> ask + banner, net:deny+none -> block network tools.
func Downgrade(requested string, cap Capability) (State, string) {
	banner := ""
	mode := requested
	if mode == "full-access" && cap == CapNone {
		mode = "workspace-write"
		banner = "sandbox full-access unavailable (capability none): downgraded to workspace-write + ask"
	}
	return State{Mode: mode, Capability: cap, NetDeny: true}, banner
}

// EffectivePerm degrades permission mode when the platform cannot enforce a
// sandbox (Plan 13 §2): auto + none -> ask.
func EffectivePerm(mode string, cap Capability) (string, string) {
	if cap == CapNone && mode == "auto" {
		return "ask", "sandbox capability none: auto downgraded to ask"
	}
	if cap == CapNone && mode == "yolo" {
		return "yolo", "yolo still audited; no kernel sandbox available"
	}
	return mode, ""
}
