package gateway

import (
	"context"
	"testing"

	"nekomata/api"
	"nekomata/internal/agent"
	"nekomata/internal/ctxeng"
	"nekomata/internal/mcp"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

// TestNMPAppCall exercises the Plan 09 §5 page round trip at the NMP
// boundary: mcp/app_call is admin-gated and resolves through the frozen
// wire-name rule, echoing the model-tool path encoding.
func TestNMPAppCall(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	eng := ctxeng.New(st)
	hub := &provider.FakeHub{P: &provider.FakeProvider{Text: "hi"}}
	rt := agent.New(st, eng, hub, tool.NewStatic(nil, nil))
	svc := agent.NewService(rt)
	mgr := mcp.NewManager()
	mgr.Add(mcp.Server{ID: "s", Transport: "http", Enabled: true, Status: "ready"}, &resPromptFake{
		tools:     []mcp.ToolDef{{Name: "calc", Description: "c"}},
		resources: []mcp.ResourceDef{{URI: "ui://app", Name: "app", MIME: "text/html"}},
	})
	if err := mgr.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	svc.MCP = mgr
	gw := New(svc)

	res, rpcErr := gw.Dispatch(ctx, "c1", api.Request{
		JSONRPC: "2.0", ID: "1", Method: "mcp/app_call",
		Params: map[string]any{"server": "s", "call_id": "page-1", "tool": "calc", "args": "{}"},
	})
	if rpcErr != nil {
		t.Fatalf("app_call: %v", rpcErr)
	}
	m := res.(map[string]any)
	if m["call_id"] != "page-1" || m["tool"] != "calc" || m["result"] != "ok" {
		t.Fatalf("app_call result: %+v", m)
	}
	if _, rpcErr := gw.Dispatch(ctx, "c1", api.Request{
		JSONRPC: "2.0", ID: "2", Method: "mcp/app_call",
		Params: map[string]any{"server": "s", "call_id": "page-2", "tool": "missing", "args": "{}"},
	}); rpcErr == nil {
		t.Fatal("unknown page tool must error")
	}

	// Admin gate: observe-scoped remote connections are denied.
	remote := NewRemote(svc)
	remote.SetScope("obs", ScopeObserve)
	if _, rpcErr := remote.Dispatch(ctx, "obs", api.Request{
		JSONRPC: "2.0", ID: "3", Method: "mcp/app_call",
		Params: map[string]any{"server": "s", "call_id": "page-3", "tool": "calc"},
	}); rpcErr == nil || rpcErr.Code != api.CodeScope {
		t.Fatalf("app_call must be admin-gated: %+v", rpcErr)
	}
}

func TestNMPAppCallScopeRank(t *testing.T) {
	if got := requiredScope("mcp/app_call"); got != ScopeAdmin {
		t.Fatalf("app_call must stay admin-gated, got %s", got)
	}
}
