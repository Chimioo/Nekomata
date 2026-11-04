package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"nekomata/internal/mcp"
	"nekomata/internal/provider"
)

type appFake struct {
	tools     []mcp.ToolDef
	resources []mcp.ResourceDef
	bodies    map[string]string
}

func (f *appFake) ListTools(context.Context) ([]mcp.ToolDef, error) { return f.tools, nil }
func (f *appFake) CallTool(_ context.Context, name, _ string) (string, error) {
	return "ran:" + name, nil
}
func (f *appFake) ListResources(context.Context) ([]mcp.ResourceDef, error) {
	return f.resources, nil
}
func (f *appFake) ReadResource(_ context.Context, uri string) (string, error) {
	if t, ok := f.bodies[uri]; ok {
		return t, nil
	}
	return "", context.DeadlineExceeded
}

func appService(t *testing.T) *Service {
	t.Helper()
	rt, _ := makeRuntime(t, &provider.FakeProvider{Text: "done"}, nil)
	svc := NewService(rt)
	mgr := mcp.NewManager()
	mgr.Add(mcp.Server{ID: "s", Transport: "http", Enabled: true, Status: "ready"}, &appFake{
		tools:     []mcp.ToolDef{{Name: "calc", Description: "c"}},
		resources: []mcp.ResourceDef{{URI: "ui://app", Name: "app", MIME: "text/html"}},
		bodies:    map[string]string{"ui://app": "<b>hi</b>"},
	})
	if err := mgr.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc.MCP = mgr
	return svc
}

func TestMCPAppCallRoundTrip(t *testing.T) {
	svc := appService(t)
	res, err := svc.MCPAppCall("s", "c-9", "calc", `{"x":1}`)
	if err != nil {
		t.Fatal(err)
	}
	if res["call_id"] != "c-9" || res["server"] != "s" || res["tool"] != "calc" {
		t.Fatalf("envelope: %+v", res)
	}
	if res["result"] != "ran:calc" {
		t.Fatalf("result: %+v", res)
	}
	if _, err := svc.MCPAppCall("s", "c-10", "missing", "{}"); err == nil {
		t.Fatal("unknown tool must error")
	}
	if _, err := svc.MCPAppCall("", "c-11", "calc", "{}"); err == nil {
		t.Fatal("missing server must error")
	}
}

func TestMCPAppEventOnHTMLRead(t *testing.T) {
	svc := appService(t)
	var got []struct {
		thread, method string
		params         map[string]any
	}
	svc.Subscribe("t1", func(threadID, method string, params map[string]any) {
		got = append(got, struct {
			thread, method string
			params         map[string]any
		}{threadID, method, params})
	})
	text, err := svc.MCPResourceRead("s", "ui://app")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].method != "mcp/app" {
		t.Fatalf("expected one mcp/app event, got %+v", got)
	}
	p := got[0].params
	if p["server"] != "s" || p["uri"] != "ui://app" || p["mime"] != "text/html" || p["csp"] != mcp.DefaultAppCSP {
		t.Fatalf("event params: %+v", p)
	}
	sum := sha256.Sum256([]byte(text))
	if p["sha256"] != hex.EncodeToString(sum[:]) {
		t.Fatalf("hash must cover delivered body: %+v", p)
	}
}

func TestMCPAppNoEventForNonApp(t *testing.T) {
	rt, _ := makeRuntime(t, &provider.FakeProvider{Text: "done"}, nil)
	svc := NewService(rt)
	mgr := mcp.NewManager()
	mgr.Add(mcp.Server{ID: "s", Transport: "http", Enabled: true, Status: "ready"}, &appFake{
		resources: []mcp.ResourceDef{
			{URI: "file:///notes.md", Name: "n", MIME: "text/markdown"},
			{URI: "ui://data", Name: "d", MIME: "application/json"},
		},
		bodies: map[string]string{"file:///notes.md": "hi", "ui://data": "{}"},
	})
	if err := mgr.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc.MCP = mgr
	fired := 0
	svc.Subscribe("t1", func(string, string, map[string]any) { fired++ })
	for _, uri := range []string{"file:///notes.md", "ui://data"} {
		if _, err := svc.MCPResourceRead("s", uri); err != nil {
			t.Fatal(err)
		}
	}
	if fired != 0 {
		t.Fatalf("non-app resources must not emit mcp/app, got %d", fired)
	}
}
