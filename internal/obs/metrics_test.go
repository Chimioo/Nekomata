package obs

import (
	"sync"
	"testing"
)

func TestMetricsBucketsAndErrors(t *testing.T) {
	m := NewMetrics()
	m.RecordCall("system/ping", 3, false)
	m.RecordCall("system/ping", 700, true)
	m.RecordCall("nope/nope", 60000, true)
	snap := m.Snapshot()
	methods, _ := snap["methods"].(map[string]any)
	ping, _ := methods["system/ping"].(map[string]any)
	if ping["calls"] != int64(2) || ping["errors"] != int64(1) {
		t.Fatalf("ping: %+v", ping)
	}
	if ping["avg_ms"] != float64(703)/2 || ping["max_ms"] != int64(700) {
		t.Fatalf("avg/max: %+v", ping)
	}
	buckets, _ := ping["buckets"].(map[string]int64)
	if buckets["5"] != 1 || buckets["1000"] != 1 {
		t.Fatalf("buckets: %+v", buckets)
	}
	unknown, _ := methods["nope/nope"].(map[string]any)
	buckets, _ = unknown["buckets"].(map[string]int64)
	if buckets["+Inf"] != 1 {
		t.Fatalf("overflow bucket: %+v", buckets)
	}
	if _, ok := snap["uptime_ms"]; !ok {
		t.Fatal("snapshot must carry uptime_ms")
	}
}

func TestMetricsEventsAndConcurrency(t *testing.T) {
	m := NewMetrics()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 125; j++ {
				m.RecordCall("m", int64(j%7), j%11 == 0)
				m.RecordEvent("item/completed")
			}
		}(i)
	}
	wg.Wait()
	snap := m.Snapshot()
	methods, _ := snap["methods"].(map[string]any)
	st, _ := methods["m"].(map[string]any)
	if st["calls"] != int64(1000) {
		t.Fatalf("calls: %+v", st)
	}
	events, _ := snap["events"].(map[string]any)
	if events["item/completed"] != int64(1000) {
		t.Fatalf("events: %+v", events)
	}
	var total int64
	buckets, _ := st["buckets"].(map[string]int64)
	for _, n := range buckets {
		total += n
	}
	if total != 1000 {
		t.Fatalf("buckets must conserve calls: %d", total)
	}
}

func TestMetricsNilSafe(t *testing.T) {
	var m *Metrics
	m.RecordCall("x", 1, false)
	m.RecordEvent("y")
	if got := m.Snapshot(); len(got) != 0 {
		t.Fatalf("nil snapshot must be empty: %+v", got)
	}
}
