package gateway

import (
	"context"
	"testing"
	"time"

	"nekomata/api"
	"nekomata/internal/agent"
	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

func TestDispatchFlow(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	eng := ctxeng.New(st)
	hub := &provider.FakeHub{P: &provider.FakeProvider{Text: "hi"}}
	tools := tool.NewStatic(nil, nil)
	rt := agent.New(st, eng, hub, tools)
	svc := &agent.Service{R: rt}
	gw := New(svc)

	res, rpcErr := gw.Dispatch(ctx, "c1", api.Request{JSONRPC: "2.0", ID: "1", Method: "initialize"})
	if rpcErr != nil || res == nil {
		t.Fatalf("init failed: %v", rpcErr)
	}
	res2, rpcErr := gw.Dispatch(ctx, "c1", api.Request{JSONRPC: "2.0", ID: "2", Method: "thread/create", Params: map[string]any{"project_id": "p", "title": "t"}})
	if rpcErr != nil {
		t.Fatalf("create failed: %v", rpcErr)
	}
	th := res2.(api.Thread)
	_, rpcErr = gw.Dispatch(ctx, "c1", api.Request{JSONRPC: "2.0", ID: "3", Method: "turn/start", Params: map[string]any{"thread_id": th.ID, "text": "hello"}})
	if rpcErr != nil {
		t.Fatalf("turn failed: %v", rpcErr)
	}
	// turn/start is asynchronous over NMP (events stream separately); poll read.
	var items []api.Item
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		res4, rpcErr := gw.Dispatch(ctx, "c1", api.Request{JSONRPC: "2.0", ID: "4", Method: "thread/read", Params: map[string]any{"thread_id": th.ID}})
		if rpcErr != nil {
			t.Fatalf("read failed: %v", rpcErr)
		}
		m := res4.(map[string]any)
		items = m["items"].([]api.Item)
		if len(items) >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(items) < 2 {
		t.Fatalf("expected >=2 items, got %d", len(items))
	}
	_ = domain.KindUserMessage
}

func TestApprovalThreadBinding(t *testing.T) {
	gw := New(nil)
	id := gw.approvals.Request("th-A", "shell", "tool", map[string]any{})
	_, rpcErr := gw.Dispatch(context.Background(), "c1", api.Request{JSONRPC: "2.0", ID: "1",
		Method: "approval/respond", Params: map[string]any{"approval_id": id, "decision": "allow", "thread_id": "th-B"}})
	if rpcErr == nil {
		t.Fatal("cross-thread approval/respond must be rejected")
	}
	res, rpcErr := gw.Dispatch(context.Background(), "c1", api.Request{JSONRPC: "2.0", ID: "2",
		Method: "approval/respond", Params: map[string]any{"approval_id": id, "decision": "allow", "thread_id": "th-A"}})
	if rpcErr != nil || res == nil {
		t.Fatalf("same-thread respond must pass: %v", rpcErr)
	}
	eid := gw.approvals.ElicitRequest("th-A", nil, "pick")
	_, rpcErr = gw.Dispatch(context.Background(), "c1", api.Request{JSONRPC: "2.0", ID: "3",
		Method: "elicit/respond", Params: map[string]any{"elicit_id": eid, "thread_id": "th-B", "result": map[string]any{}}})
	if rpcErr == nil {
		t.Fatal("cross-thread elicit/respond must be rejected")
	}
}
