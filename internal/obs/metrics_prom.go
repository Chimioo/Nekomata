package obs

import (
	"fmt"
	"sort"
	"strings"
)

// PrometheusText renders the in-process recorder in Prometheus exposition
// format (Plan 15 §1: OTel/Prometheus stay optional and off by default).
// Dependency-free: scraped only when the operator enables it (e.g. gateway
// system/info already exposes Snapshot; a /metrics wire-up can serve this).
// Metric names: nekomata_nmp_calls_total{method,failed},
// nekomata_nmp_latency_ms_{avg,max}, nekomata_events_total{event}.
func (m *Metrics) PrometheusText() string {
	if m == nil {
		return ""
	}
	snap := m.Snapshot()
	methods, _ := snap["methods"].(map[string]any)
	events, _ := snap["events"].(map[string]any)
	names := make([]string, 0, len(methods))
	for n := range methods {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		st, _ := methods[n].(map[string]any)
		calls, _ := st["calls"].(int64)
		errs, _ := st["errors"].(int64)
		avg, _ := st["avg_ms"].(float64)
		max, _ := st["max_ms"].(int64)
		q := fmt.Sprintf("%q", n)
		fmt.Fprintf(&b, "nekomata_nmp_calls_total{method=%s,failed=\"false\"} %d\n", q, calls-errs)
		fmt.Fprintf(&b, "nekomata_nmp_calls_total{method=%s,failed=\"true\"} %d\n", q, errs)
		fmt.Fprintf(&b, "nekomata_nmp_latency_ms_avg{method=%s} %g\n", q, avg)
		fmt.Fprintf(&b, "nekomata_nmp_latency_ms_max{method=%s} %d\n", q, max)
	}
	evNames := make([]string, 0, len(events))
	for n := range events {
		evNames = append(evNames, n)
	}
	sort.Strings(evNames)
	for _, n := range evNames {
		v, _ := events[n].(int64)
		fmt.Fprintf(&b, "nekomata_events_total{event=%q} %d\n", n, v)
	}
	return b.String()
}
