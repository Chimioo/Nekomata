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

func harness(text string, tc []provider.ToolCallFrag) (*Runtime, string) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	th := domain.Thread{ID: string(domain.NewID()), ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1}
	_ = st.CreateThread(ctx, th)
	eng := ctxeng.New(st)
	hub := &provider.FakeHub{P: &provider.FakeProvider{Text: text, ToolCalls: tc}}
	tools := tool.NewStatic([]tool.Tool{{Name: "echo", Description: "echo"}}, func(ctx context.Context, c tool.Call) (tool.Result, error) {
		return tool.Result{CallID: c.CallID, Name: c.Name, OK: true, Text: "tool-ok:" + c.ArgsJSON}, nil
	})
	return New(st, eng, hub, tools), th.ID
}

func TestStartTurnText(t *testing.T) {
	rt, tid := harness("hello", nil)
	ctx := context.Background()
	turnID, err := rt.StartTurn(ctx, tid, "hi", StartOpts{ProviderID: "fake", Model: "fake-1"})
	if err != nil || turnID == "" {
		t.Fatalf("start failed: %v", err)
	}
	items, _ := rt.st.ListItems(ctx, tid, 0, 100)
	if len(items) != 4 {
		t.Fatalf("expected 4 items (user/env/asst/stats), got %d", len(items))
	}
}

func TestStartTurnToolRound(t *testing.T) {
	tc := []provider.ToolCallFrag{{CallID: "c1", Name: "echo", ArgsJSON: "{}"}}
	rt, tid := harness("", tc)
	ctx := context.Background()
	if _, err := rt.StartTurn(ctx, tid, "run tool", StartOpts{ProviderID: "fake", Model: "fake-1"}); err != nil {
		t.Fatal(err)
	}
	items, _ := rt.st.ListItems(ctx, tid, 0, 100)
	kinds := map[string]int{}
	for _, it := range items {
		kinds[it.Kind]++
	}
	if kinds[domain.KindToolCall] != 1 || kinds[domain.KindToolResult] != 1 {
		t.Fatalf("tool round missing: %v", kinds)
	}
}
