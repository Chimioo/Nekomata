package gateway

import (
	"context"
	"testing"

	"nekomata/api"
	"nekomata/internal/agent"
	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

// TestTurnCompactDispatch covers the manual /compact NMP surface:
// adv-only, item payload, chat scope, and the empty-thread error path.
func TestTurnCompactDispatch(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	for _, turn := range []string{"kA", "kB"} {
		_ = st.CreateTurn(ctx, store.Turn{ID: turn, ThreadID: tid, Status: "completed", StartedAt: 1})
	}
	for i := 0; i < 6; i++ {
		turn := "kA"
		if i >= 4 {
			turn = "kB"
		}
		_, _ = st.AppendItem(ctx, store.Item{
			ThreadID: tid, TurnID: &turn,
			Kind: domain.KindUserMessage, Origin: domain.OriginUser,
			ModelRole: domain.RoleUser, Vis: 15, Status: "completed",
			Payload: map[string]any{"text": "compact me please"},
		})
	}
	eng := ctxeng.New(st)
	hub := &provider.FakeHub{P: &provider.FakeProvider{Text: "hi"}}
	svc := agent.NewService(agent.New(st, eng, hub, tool.NewStatic(nil, nil)))
	gw := New(svc)

	res, rpcErr := gw.Dispatch(ctx, "c1", api.Request{
		JSONRPC: "2.0", ID: "1", Method: "turn/compact",
		Params: map[string]any{"thread_id": tid, "focus": "ship it"},
	})
	if rpcErr != nil {
		t.Fatalf("compact: %v", rpcErr)
	}
	item, _ := res.(map[string]any)["item"].(api.Item)
	if item.Kind != domain.KindCompaction {
		t.Fatalf("item: %+v", res)
	}

	if _, rpcErr := gw.Dispatch(ctx, "c1", api.Request{
		JSONRPC: "2.0", ID: "2", Method: "turn/compact",
		Params: map[string]any{"thread_id": "nope"},
	}); rpcErr == nil {
		t.Fatal("unknown thread must error")
	}

	// Non-adv cores report unsupported; observe scope is denied (chat).
	if _, rpcErr := New(stubCore{}).Dispatch(ctx, "c1", api.Request{
		JSONRPC: "2.0", ID: "3", Method: "turn/compact", Params: map[string]any{},
	}); rpcErr == nil {
		t.Fatal("non-adv core must be unsupported")
	}
	remote := NewRemote(svc)
	remote.SetScope("obs", ScopeObserve)
	if _, rpcErr := remote.Dispatch(ctx, "obs", api.Request{
		JSONRPC: "2.0", ID: "4", Method: "turn/compact",
		Params: map[string]any{"thread_id": tid},
	}); rpcErr == nil || rpcErr.Code != api.CodeScope {
		t.Fatalf("observe must be denied: %+v", rpcErr)
	}
	remote.SetScope("chat", ScopeChat)
	if _, rpcErr := remote.Dispatch(ctx, "chat", api.Request{
		JSONRPC: "2.0", ID: "5", Method: "turn/compact",
		Params: map[string]any{"thread_id": tid},
	}); rpcErr != nil && rpcErr.Code == api.CodeScope {
		t.Fatalf("chat scope must pass auth: %+v", rpcErr)
	}
}
