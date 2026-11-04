package agent

import (
	"context"
	"testing"

	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

// zeroWindowProvider advertises no context window so pricing.toml decides.
type zeroWindowProvider struct {
	*provider.FakeProvider
}

func (z *zeroWindowProvider) Capabilities(string) provider.ModelCaps {
	c := z.FakeProvider.Capabilities("")
	c.Context = 0
	return c
}

func seedTwoTurns(t *testing.T, st store.Store, tid string) {
	t.Helper()
	ctx := context.Background()
	for _, turn := range []string{"turn-A", "turn-B"} {
		if err := st.CreateTurn(ctx, store.Turn{ID: turn, ThreadID: tid, Status: "completed", StartedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 6; i++ {
		turn := "turn-A"
		if i >= 4 {
			turn = "turn-B"
		}
		if _, err := st.AppendItem(ctx, store.Item{
			ThreadID: tid, TurnID: &turn,
			Kind: domain.KindUserMessage, Origin: domain.OriginUser,
			ModelRole: domain.RoleUser, Vis: 15, Status: "completed",
			Payload: map[string]any{"text": "seed message number for window test payload"},
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func compactionPresent(t *testing.T, st store.Store, tid string) bool {
	t.Helper()
	items, err := st.ListItems(context.Background(), tid, 0, 4000)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Kind == domain.KindCompaction {
			return true
		}
	}
	return false
}

func windowRuntime(t *testing.T, p provider.Provider, pricer *provider.Pricer) (*Runtime, string) {
	t.Helper()
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	seedTwoTurns(t, st, tid)
	hub := &provider.FakeHub{P: p}
	rt := New(st, ctxeng.New(st), hub, tool.NewStatic(nil, nil))
	rt.PermMode = "auto"
	rt.Pricer = pricer
	return rt, tid
}

func TestPricingWindowTriggersCompaction(t *testing.T) {
	inner := &provider.FakeProvider{Text: "done"}
	rt, tid := windowRuntime(t, &zeroWindowProvider{inner}, nil)
	pricer := provider.NewPricer()
	pricer.Set("m", provider.Price{ContextWindow: 100})
	rt.Pricer = pricer
	if _, err := rt.StartTurn(context.Background(), tid, "go", StartOpts{ProviderID: "fake", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if !compactionPresent(t, rt.st, tid) {
		t.Fatal("tiny pricing window must trigger compaction")
	}
}

func TestCapsWindowBeatsPricing(t *testing.T) {
	// FakeProvider advertises Context 128000: with the same small history and
	// the same tiny pricing table, the caps window suppresses compaction.
	inner := &provider.FakeProvider{Text: "done"}
	rt, tid := windowRuntime(t, inner, nil)
	pricer := provider.NewPricer()
	pricer.Set("m", provider.Price{ContextWindow: 100})
	rt.Pricer = pricer
	if _, err := rt.StartTurn(context.Background(), tid, "go", StartOpts{ProviderID: "fake", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if compactionPresent(t, rt.st, tid) {
		t.Fatal("caps window must beat pricing window")
	}
}
