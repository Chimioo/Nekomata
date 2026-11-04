package agent

import (
	"context"
	"testing"

	"nekomata/internal/domain"
	"nekomata/internal/provider"
)

func usageOf(t *testing.T, rt *Runtime, tid string) (cost int64, statsCost any) {
	t.Helper()
	rows, err := rt.st.ListUsage(context.Background(), tid, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("usage rows: %+v %v", rows, err)
	}
	items, _ := rt.st.ListItems(context.Background(), tid, 0, 100)
	for _, it := range items {
		if it.Kind == domain.KindTurnStats {
			statsCost = it.Payload["costMicro"]
		}
	}
	return rows[0].CostMicro, statsCost
}

func TestTurnCostMicroPriced(t *testing.T) {
	rt, tid := makeRuntime(t, &provider.FakeProvider{
		Text:  "done",
		Usage: &provider.Usage{InTok: 1000000, OutTok: 500000},
	}, nil)
	rt.PermMode = "auto"
	rt.Pricer = provider.NewPricer()
	rt.Pricer.Set("m", provider.Price{InputPerMTok: 1000000, OutputPerMTok: 2000000})
	if _, err := rt.StartTurn(context.Background(), tid, "go", StartOpts{ProviderID: "fake", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	cost, statsCost := usageOf(t, rt, tid)
	if cost != 2000000 {
		t.Fatalf("usage cost_micro: got %d want 2000000", cost)
	}
	if statsCost != int64(2000000) && statsCost != float64(2000000) {
		t.Fatalf("turn_stats costMicro: %+v", statsCost)
	}
	svc := NewService(rt)
	maps, err := svc.Usage(tid, 10)
	if err != nil || len(maps) != 1 {
		t.Fatalf("service usage: %+v %v", maps, err)
	}
	if maps[0]["cost_micro"] != int64(2000000) {
		t.Fatalf("service cost_micro: %+v", maps[0])
	}
	if maps[0]["unpriced"] != false {
		t.Fatalf("priced model must not be unpriced: %+v", maps[0])
	}
}

func TestTurnCostMicroUnpriced(t *testing.T) {
	rt, tid := makeRuntime(t, &provider.FakeProvider{
		Text:  "done",
		Usage: &provider.Usage{InTok: 1000, OutTok: 500},
	}, nil)
	rt.PermMode = "auto"
	// No pricer: unknown models cost 0 and report unpriced.
	if _, err := rt.StartTurn(context.Background(), tid, "go", StartOpts{ProviderID: "fake", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	cost, _ := usageOf(t, rt, tid)
	if cost != 0 {
		t.Fatalf("unpriced cost must be 0, got %d", cost)
	}
	svc := NewService(rt)
	maps, err := svc.Usage(tid, 10)
	if err != nil || len(maps) != 1 || maps[0]["unpriced"] != true {
		t.Fatalf("unpriced flag: %+v %v", maps, err)
	}
}
