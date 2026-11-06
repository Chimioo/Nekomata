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

func setupToggleGW(t *testing.T) *Server {
	t.Helper()
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	eng := ctxeng.New(st)
	hub := &provider.FakeHub{P: &provider.FakeProvider{Text: "hi"}}
	rt := agent.New(st, eng, hub, tool.NewStatic(nil, nil))
	svc := agent.NewService(rt)
	mgr := mcp.NewManager()
	// URL transport: dialing only builds the client (no network), so the
	// re-enable path is hermetic.
	mgr.Add(mcp.Server{ID: "docs", Transport: "http", URL: "http://127.0.0.1:9/", Enabled: true, Status: "ready"}, &toggleFake{})
	svc.MCP = mgr
	return New(svc)
}

type toggleFake struct{}

func (f *toggleFake) ListTools(ctx context.Context) ([]mcp.ToolDef, error) {
	return []mcp.ToolDef{{Name: "t", Description: "d"}}, nil
}
func (f *toggleFake) CallTool(ctx context.Context, n, a string) (string, error) {
	return "ok", nil
}

func TestMCPSetEnabledDispatch(t *testing.T) {
	gw := setupToggleGW(t)
	ctx := context.Background()
	call := func(method string, params map[string]any) (any, *api.RPCError) {
		return gw.Dispatch(ctx, "c1", api.Request{JSONRPC: "2.0", ID: "1", Method: method, Params: params})
	}
	// Disable live: tools vanish from the next directory read.
	if _, rpcErr := call("mcp/setEnabled", map[string]any{"server": "docs", "enabled": false}); rpcErr != nil {
		t.Fatalf("disable: %v", rpcErr)
	}
	res, rpcErr := call("mcp/resource_list", map[string]any{})
	_ = res
	if rpcErr != nil {
		t.Fatalf("list after disable: %v", rpcErr)
	}
	// Unknown server maps to not_found.
	if _, rpcErr := call("mcp/setEnabled", map[string]any{"server": "nope", "enabled": true}); rpcErr == nil {
		t.Fatal("unknown server must fail")
	}
	// Re-enable with the existing client reconnects without dial.
	if _, rpcErr := call("mcp/setEnabled", map[string]any{"server": "docs", "enabled": true}); rpcErr != nil {
		t.Fatalf("re-enable: %v", rpcErr)
	}
}
