package agent

import (
	"context"
	"fmt"
)

// Sub-agent surface (Plan 06 §5: P2, reserved interface).
// A sub-thread has parent_thread_id, an independent actor, and no history
// inheritance (task description + file refs only); the parent invokes it via
// a sub_start tool and receives the result as tool_result. Full runtime
// (spawning, budgets, cancellation propagation) is P2 scope-gated: until a
// product decision enables it, StartSub returns ErrSubAgentReserved so callers
// and UI get an explicit signal instead of a silent missing tool.

// ErrSubAgentReserved marks the P2 gate (Plan 06 §5).
var ErrSubAgentReserved = fmt.Errorf("subagent: reserved (P2, Plan 06 §5)")

// SubSpec is the minimal P2 spawn contract.
type SubSpec struct {
	ParentThreadID string
	Task           string
	FileRefs       []string
}

// SubRunner spawns SubSpec; the P2 implementation will return a child turn id.
type SubRunner interface {
	StartSub(ctx context.Context, spec SubSpec) (string, error)
}

// ReservedSubRunner is the default wiring: explicit P2 gate.
type ReservedSubRunner struct{}

func (ReservedSubRunner) StartSub(_ context.Context, _ SubSpec) (string, error) {
	return "", ErrSubAgentReserved
}
