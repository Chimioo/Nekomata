package relay

import (
	"fmt"
	"sync"
	"time"
)

// Router forwards opaque frames by core_id (Plan 14 S4).
// M2 skeleton: relay never inspects payload (E2E Noise lands in M6);
// optional short offline buffer (wake-up semantics) with TTL.
// Transport bearers (outbound WS from Core and UI) attach in M2.
type Router struct {
	mu      sync.Mutex
	boxes   map[string]*mailbox
	BufSize int
	BufTTL  time.Duration
	now     func() time.Time
}

type frame struct {
	payload []byte
	at      time.Time
}

type mailbox struct {
	frames []frame
}

func NewRouter() *Router {
	return &Router{boxes: map[string]*mailbox{}, BufSize: 64, BufTTL: 60 * time.Second, now: time.Now}
}

// Push buffers one opaque frame for coreID (sender already authenticated).
func (r *Router) Push(coreID string, payload []byte) error {
	if coreID == "" {
		return fmt.Errorf("core_id required")
	}
	if len(payload) == 0 {
		return fmt.Errorf("empty frame")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	mb := r.boxes[coreID]
	if mb == nil {
		mb = &mailbox{}
		r.boxes[coreID] = mb
	}
	mb.frames = append(mb.frames, frame{payload: append([]byte(nil), payload...), at: r.now()})
	for len(mb.frames) > r.BufSize {
		mb.frames = mb.frames[1:]
	}
	return nil
}

// Pull drains buffered frames for coreID, dropping expired ones.
func (r *Router) Pull(coreID string) [][]byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	mb := r.boxes[coreID]
	if mb == nil {
		return nil
	}
	var out [][]byte
	kept := mb.frames[:0]
	for _, f := range mb.frames {
		if r.now().Sub(f.at) > r.BufTTL {
			continue
		}
		out = append(out, f.payload)
	}
	mb.frames = kept[:0]
	return out
}

// Pending reports buffered (unexpired) count without draining.
func (r *Router) Pending(coreID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	mb := r.boxes[coreID]
	if mb == nil {
		return 0
	}
	n := 0
	for _, f := range mb.frames {
		if r.now().Sub(f.at) <= r.BufTTL {
			n++
		}
	}
	return n
}
