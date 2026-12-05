package gateway

import (
	"strings"
	"sync"
)

// SessionQueue is the NMP-layer backpressure owner (Plan 01 S7).
// control (approval/elicit/turn/*) is never merged and never dropped;
// only item/delta+presence may merge. Quotas: control 64 + data 256.
// transport only exposes CloseNotify (see transport package).
type SessionQueue struct {
	mu       sync.Mutex
	control  [][]byte
	data     []queuedFrame
	combined int64 // total_bytes guard: merged delta bytes conserved
}

// queuedFrame keeps the method beside its frame so coalescing no longer has
// to re-parse JSON on every Push to discover the previous frame's method.
type queuedFrame struct {
	frame  []byte
	method string
}

const (
	maxControl = 64
	maxData    = 256
)

// Push classifies and enqueues; control overflow errors (backpressure to actor),
// data overflow drops the oldest data frame (snapshot reconnect covers it).
func (q *SessionQueue) Push(frame []byte, method string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if isControlMethod(method) {
		if len(q.control) >= maxControl {
			return errQueueFull{}
		}
		q.control = append(q.control, append([]byte(nil), frame...))
		q.combined += int64(len(frame))
		return nil
	}
	if isMergeableMethod(method) && len(q.data) > 0 && q.data[len(q.data)-1].method == method {
		prev := q.data[len(q.data)-1].frame
		q.combined -= int64(len(prev))
		// prev is owned by the queue, so appending in place reuses its
		// capacity when available (still one logical merged frame).
		merged := append(prev, '\n')
		merged = append(merged, frame...)
		q.combined += int64(len(merged))
		q.data[len(q.data)-1].frame = merged
		return nil
	}
	if len(q.data) >= maxData {
		q.combined -= int64(len(q.data[0].frame))
		q.data[0] = queuedFrame{} // drop the reference so old bytes can be GC'd
		q.data = q.data[1:]
	}
	q.data = append(q.data, queuedFrame{frame: append([]byte(nil), frame...), method: method})
	q.combined += int64(len(frame))
	return nil
}

// Pop returns the next frame, control first.
func (q *SessionQueue) Pop() ([]byte, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.control) > 0 {
		f := q.control[0]
		q.control[0] = nil // release the popped frame
		q.control = q.control[1:]
		q.combined -= int64(len(f))
		return f, true
	}
	if len(q.data) > 0 {
		f := q.data[0].frame
		q.data[0] = queuedFrame{} // release the popped frame
		q.data = q.data[1:]
		q.combined -= int64(len(f))
		return f, true
	}
	return nil, false
}

// Len reports queued counts.
func (q *SessionQueue) Len() (control, data int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.control), len(q.data)
}

func isControlMethod(m string) bool {
	return strings.HasPrefix(m, "approval/") || strings.HasPrefix(m, "elicit/") || strings.HasPrefix(m, "turn/")
}

func isMergeableMethod(m string) bool {
	return m == "item/delta" || m == "presence/update"
}

func lastMethod(frame []byte) string {
	s := string(frame)
	i := strings.Index(s, `"method":"`)
	if i < 0 {
		i = strings.Index(s, `"method": "`)
		if i < 0 {
			return ""
		}
		s = s[i+len(`"method": "`):]
	} else {
		s = s[i+len(`"method":"`):]
	}
	j := strings.Index(s, `"`)
	if j < 0 {
		return ""
	}
	return s[:j]
}

type errQueueFull struct{}

func (errQueueFull) Error() string { return "session queue full (control backpressure)" }
