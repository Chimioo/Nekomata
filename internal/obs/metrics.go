package obs

import (
	"fmt"
	"sync"
	"time"
)

// LatencyBucketsMs bounds the per-method latency histogram (Plan 15 §1:
// OTel/Prometheus stay optional and off; this in-process recorder is always
// on and dependency-free).
var LatencyBucketsMs = []int64{1, 5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000}

// MethodStats is one method's call/latency aggregate. Buckets has
// len(LatencyBucketsMs)+1 slots; the last slot is the +Inf overflow.
type MethodStats struct {
	Calls   int64
	Errors  int64
	TotalMs int64
	MaxMs   int64
	Buckets []int64
}

// Metrics is a lock-guarded in-process recorder (Plan 15 §1). Use
// NewMetrics; the zero value is valid but reports epoch uptime.
type Metrics struct {
	mu        sync.Mutex
	startedAt int64
	methods   map[string]*MethodStats
	events    map[string]int64
}

func NewMetrics() *Metrics {
	return &Metrics{startedAt: time.Now().UTC().UnixMilli(), methods: map[string]*MethodStats{}, events: map[string]int64{}}
}

// RecordCall logs one NMP dispatch with its handler latency.
func (m *Metrics) RecordCall(method string, latencyMs int64, failed bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.methods[method]
	if st == nil {
		st = &MethodStats{Buckets: make([]int64, len(LatencyBucketsMs)+1)}
		m.methods[method] = st
	}
	st.Calls++
	if failed {
		st.Errors++
	}
	if latencyMs < 0 {
		latencyMs = 0
	}
	st.TotalMs += latencyMs
	if latencyMs > st.MaxMs {
		st.MaxMs = latencyMs
	}
	placed := false
	for i, b := range LatencyBucketsMs {
		if latencyMs <= b {
			st.Buckets[i]++
			placed = true
			break
		}
	}
	if !placed {
		st.Buckets[len(st.Buckets)-1]++
	}
}

// RecordEvent counts one fanned-out server event (throughput signal).
func (m *Metrics) RecordEvent(method string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events[method]++
}

// Snapshot renders JSON-ready aggregates (counters + avg/max latency).
func (m *Metrics) Snapshot() map[string]any {
	if m == nil {
		return map[string]any{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	methods := make(map[string]any, len(m.methods))
	for name, st := range m.methods {
		avg := 0.0
		if st.Calls > 0 {
			avg = float64(st.TotalMs) / float64(st.Calls)
		}
		buckets := make(map[string]int64, len(st.Buckets))
		for i, n := range st.Buckets {
			key := "+Inf"
			if i < len(LatencyBucketsMs) {
				key = fmt.Sprint(LatencyBucketsMs[i])
			}
			buckets[key] = n
		}
		methods[name] = map[string]any{
			"calls": st.Calls, "errors": st.Errors,
			"avg_ms": avg, "max_ms": st.MaxMs, "buckets": buckets,
		}
	}
	events := make(map[string]any, len(m.events))
	for name, n := range m.events {
		events[name] = n
	}
	return map[string]any{
		"uptime_ms": time.Now().UTC().UnixMilli() - m.startedAt,
		"methods":   methods, "events": events,
	}
}
