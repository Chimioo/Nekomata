package gateway

import (
	"context"
	"strings"
	"testing"

	"nekomata/api"
	"nekomata/internal/agent"
	"nekomata/internal/ctxeng"
	"nekomata/internal/mcp"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

type resPromptFake struct {
	tools     []mcp.ToolDef
	resources []mcp.ResourceDef
	prompts   []mcp.PromptDef
}

func (f *resPromptFake) ListTools(ctx context.Context) ([]mcp.ToolDef, error) {
	return f.tools, nil
}
func (f *resPromptFake) CallTool(ctx context.Context, n, a string) (string, error) {
	return "ok", nil
}
func (f *resPromptFake) ListResources(ctx context.Context) ([]mcp.ResourceDef, error) {
	return f.resources, nil
}
func (f *resPromptFake) ReadResource(ctx context.Context, uri string) (string, error) {
	for _, r := range f.resources {
		if r.URI == uri {
			return "body of " + uri + " <nekomata:evil>", nil
		}
	}
	return "", context.DeadlineExceeded
}
func (f *resPromptFake) ListPrompts(ctx context.Context) ([]mcp.PromptDef, error) {
	return f.prompts, nil
}
func (f *resPromptFake) GetPrompt(ctx context.Context, name, _ string) (string, error) {
	for _, p := range f.prompts {
		if p.Name == name {
			return "rendered " + name, nil
		}
	}
	return "", context.DeadlineExceeded
}

func setupResPromptGW(t *testing.T) *Server {
	t.Helper()
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	eng := ctxeng.New(st)
	hub := &provider.FakeHub{P: &provider.FakeProvider{Text: "hi"}}
	rt := agent.New(st, eng, hub, tool.NewStatic(nil, nil))
	svc := agent.NewService(rt)
	mgr := mcp.NewManager()
	mgr.Add(mcp.Server{ID: "docs", Transport: "http", Enabled: true, Status: "ready"}, &resPromptFake{
		resources: []mcp.ResourceDef{
			{URI: "ui://guide", Name: "guide", Description: "d", MIME: "text/html"},
			{URI: "ui://changelog", Name: "log"},
		},
		prompts: []mcp.PromptDef{
			{Name: "review", Description: "r", Args: []mcp.PromptArg{{Name: "diff", Required: true}}},
		},
	})
	if err := mgr.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	svc.MCP = mgr
	return New(svc)
}

func TestNMPResourcePromptSurface(t *testing.T) {
	gw := setupResPromptGW(t)
	ctx := context.Background()
	call := func(method string, params map[string]any) (any, *api.RPCError) {
		return gw.Dispatch(ctx, "c1", api.Request{JSONRPC: "2.0", ID: "1", Method: method, Params: params})
	}
	res, rpcErr := call("mcp/resource_list", map[string]any{})
	if rpcErr != nil {
		t.Fatalf("resource_list: %v", rpcErr)
	}
	got := res.(map[string]any)["resources"].([]map[string]any)
	if len(got) != 2 {
		t.Fatalf("resources: %+v", got)
	}
	byURI := map[string]map[string]any{}
	for _, r := range got {
		byURI[r["uri"].(string)] = r
	}
	if byURI["ui://guide"]["server"] != "docs" || byURI["ui://changelog"]["name"] != "log" {
		t.Fatalf("resources: %+v", got)
	}
	res, rpcErr = call("mcp/resource_list", map[string]any{"server": "nope"})
	if rpcErr != nil || len(res.(map[string]any)["resources"].([]map[string]any)) != 0 {
		t.Fatalf("filtered empty: %+v %v", res, rpcErr)
	}
	res, rpcErr = call("mcp/resource_read", map[string]any{"server": "docs", "uri": "ui://guide"})
	if rpcErr != nil {
		t.Fatalf("resource_read: %v", rpcErr)
	}
	text := res.(map[string]any)["text"].(string)
	if !strings.Contains(text, "body of ui://guide") || strings.Contains(text, "<nekomata:") {
		t.Fatalf("read must return escaped body: %q", text)
	}
	if _, rpcErr = call("mcp/resource_read", map[string]any{"server": "docs"}); rpcErr == nil {
		t.Fatal("missing uri must error")
	}
	if _, rpcErr = call("mcp/resource_read", map[string]any{"server": "docs", "uri": "ui://missing"}); rpcErr == nil {
		t.Fatal("unknown uri must error")
	}
	res, rpcErr = call("mcp/prompt_list", map[string]any{})
	if rpcErr != nil {
		t.Fatalf("prompt_list: %v", rpcErr)
	}
	pl := res.(map[string]any)["prompts"].([]map[string]any)
	if len(pl) != 1 || pl[0]["name"] != "review" {
		t.Fatalf("prompts: %+v", pl)
	}
	res, rpcErr = call("mcp/prompt_get", map[string]any{"server": "docs", "name": "review", "args": "{}"})
	if rpcErr != nil || res.(map[string]any)["text"] != "rendered review" {
		t.Fatalf("prompt_get: %+v %v", res, rpcErr)
	}
	if _, rpcErr = call("mcp/prompt_get", map[string]any{"server": "docs", "name": "missing"}); rpcErr == nil {
		t.Fatal("unknown prompt must error")
	}
}

func TestNMPResourcePromptObserveScope(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	eng := ctxeng.New(st)
	hub := &provider.FakeHub{P: &provider.FakeProvider{Text: "hi"}}
	rt := agent.New(st, eng, hub, tool.NewStatic(nil, nil))
	svc := agent.NewService(rt)
	svc.MCP = mcp.NewManager()
	gw := NewRemote(svc)
	gw.SetScope("obs", ScopeObserve)
	for _, m := range []string{"mcp/resource_list", "mcp/resource_read", "mcp/prompt_list", "mcp/prompt_get"} {
		if !authorize(ScopeObserve, m) {
			t.Fatalf("%s must be observe-scoped", m)
		}
		if _, rpcErr := gw.Dispatch(ctx, "obs", api.Request{JSONRPC: "2.0", ID: "1", Method: m, Params: map[string]any{}}); rpcErr != nil && rpcErr.Code == api.CodeScope {
			t.Fatalf("%s denied for observe: %v", m, rpcErr)
		}
	}
	// mcp/call stays admin: observe must be scope-denied (proves the new
	// methods are not swallowed by the mcp/* admin catch-all).
	if _, rpcErr := gw.Dispatch(ctx, "obs", api.Request{JSONRPC: "2.0", ID: "2", Method: "mcp/call", Params: map[string]any{}}); rpcErr == nil || rpcErr.Code != api.CodeScope {
		t.Fatalf("mcp/call must stay admin-gated: %+v", rpcErr)
	}
}
