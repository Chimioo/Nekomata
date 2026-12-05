package obs

import (
	"strings"
	"testing"
)

func TestPrometheusText(t *testing.T) {
	m := NewMetrics()
	m.RecordCall("system/ping", 10, false)
	m.RecordCall("system/ping", 20, true)
	m.RecordEvent("item/completed")
	txt := m.PrometheusText()
	for _, want := range []string{
		`nekomata_nmp_calls_total{method="system/ping",failed="false"} 1`,
		`nekomata_nmp_calls_total{method="system/ping",failed="true"} 1`,
		`nekomata_nmp_latency_ms_avg{method="system/ping"}`,
		`nekomata_nmp_latency_ms_max{method="system/ping"} 20`,
		`nekomata_events_total{event="item/completed"} 1`,
	} {
		if !strings.Contains(txt, want) {
			t.Fatalf("missing %q in:\n%s", want, txt)
		}
	}
	if got := (*Metrics)(nil).PrometheusText(); got != "" {
		t.Fatalf("nil must render empty, got %q", got)
	}
}
