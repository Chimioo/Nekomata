package transport

import (
	"math/rand"
	"sync"
	"time"
)

// Faults describes injected transport faults (Plan 17 FaultTransport).
type Faults struct {
	DropRate   float64 // drop data frames (control never dropped)
	DupRate    float64
	DelayMaxMs int
	Reorder    bool
	Seed       int64
}

// FaultTransport wraps an in-memory frame queue with loss/delay/dup/reorder.
// Control frames (approval/*, turn/*) bypass faults; only item/delta+presence
// class frames are subject to drop/merge (Plan 01 S7).
type FaultTransport struct {
	mu     sync.Mutex
	rng    *rand.Rand
	faults Faults
	queue  [][]byte
	closed bool
}

func NewFaultTransport(f Faults) *FaultTransport {
	src := f.Seed
	if src == 0 {
		src = 1
	}
	return &FaultTransport{rng: rand.New(rand.NewSource(src)), faults: f}
}

func (t *FaultTransport) Kind() string { return "fault" }

func isControlFrame(p []byte) bool {
	for _, k := range []string{`"approval/`, `"turn/`, `"elicit/`} {
		if contains(p, k) {
			return true
		}
	}
	return false
}

func contains(b []byte, s string) bool {
	if len(s) > len(b) {
		return false
	}
	for i := 0; i+len(s) <= len(b); i++ {
		if string(b[i:i+len(s)]) == s {
			return true
		}
	}
	return false
}

func (t *FaultTransport) SendFrame(payload []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return errClosed()
	}
	control := isControlFrame(payload)
	if !control && t.rng.Float64() < t.faults.DropRate {
		return nil // dropped, sender-side loss
	}
	cp := append([]byte(nil), payload...)
	t.queue = append(t.queue, cp)
	if !control && t.rng.Float64() < t.faults.DupRate {
		t.queue = append(t.queue, append([]byte(nil), payload...))
	}
	if t.faults.Reorder && len(t.queue) >= 2 && !control && t.rng.Intn(2) == 0 {
		n := len(t.queue)
		t.queue[n-1], t.queue[n-2] = t.queue[n-2], t.queue[n-1]
	}
	return nil
}

func (t *FaultTransport) RecvFrame() ([]byte, error) {
	for {
		t.mu.Lock()
		if len(t.queue) > 0 {
			f := t.queue[0]
			t.queue = t.queue[1:]
			t.mu.Unlock()
			if d := t.faults.DelayMaxMs; d > 0 {
				time.Sleep(time.Duration(t.rng.Intn(d+1)) * time.Millisecond)
			}
			return f, nil
		}
		if t.closed {
			t.mu.Unlock()
			return nil, errClosed()
		}
		t.mu.Unlock()
		time.Sleep(2 * time.Millisecond)
	}
}

func (t *FaultTransport) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	return nil
}

func errClosed() error { return errTransportClosed{} }

type errTransportClosed struct{}

func (errTransportClosed) Error() string { return "transport closed" }
