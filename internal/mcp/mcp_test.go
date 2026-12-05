package mcp

import (
	"context"
	"testing"
)

type fakeClient struct{ tools []ToolDef }

func (f fakeClient) ListTools(ctx context.Context) ([]ToolDef, error) { return f.tools, nil }
func (f fakeClient) CallTool(ctx context.Context, name, args string) (string, error) {
	return "ok:" + name, nil
}

func TestNamespacingAndApproval(t *testing.T) {
	m := NewManager()
	m.Add(Server{ID: "GitHub", Transport: "http", URL: "http://x", Enabled: true, Status: "ready", Approval: ""},
		fakeClient{tools: []ToolDef{{Name: "Get_Repo", Description: "d"}}})
	if err := m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	tools := m.Tools()
	if len(tools) != 1 {
		t.Fatalf("expected 1, got %+v", tools)
	}
	if tools[0].Wire != "mcp__github__get_repo" {
		t.Fatalf("bad wire: %s", tools[0].Wire)
	}
	if !tools[0].NeedsApproval {
		t.Fatal("default ask => serial")
	}
	srv, real, ok := m.RealName("mcp__github__get_repo")
	if !ok || srv != "GitHub" || real != "Get_Repo" {
		t.Fatalf("reverse map broken: %s %s %v", srv, real, ok)
	}
}

func TestAllowDenyFilter(t *testing.T) {
	m := NewManager()
	m.Add(Server{ID: "s", Transport: "http", Enabled: true, Status: "ready",
		ToolsAllow: []string{"get_*"}, ToolsDeny: []string{"get_secret"}},
		fakeClient{tools: []ToolDef{{Name: "get_a"}, {Name: "get_secret"}, {Name: "other"}}})
	_ = m.Refresh(context.Background())
	tools := m.Tools()
	if len(tools) != 1 || tools[0].Real != "get_a" {
		t.Fatalf("filter wrong: %+v", tools)
	}
}

func TestToolListTestAndRemove(t *testing.T) {
	m := NewManager()
	m.Add(Server{ID: "docs", Transport: "http", URL: "http://x", Enabled: true, Status: "starting"},
		fakeClient{tools: []ToolDef{{Name: "search", Description: "Search docs", Schema: `{"type":"object"}`}}})
	res, err := m.Test(context.Background(), "docs")
	if err != nil || res["ok"] != true || res["tools"] != 1 {
		t.Fatalf("Test unexpected: res=%+v err=%v", res, err)
	}
	tl := m.ToolList("docs")
	if len(tl) != 1 || tl[0]["wire"] != "mcp__docs__search" || tl[0]["schema"] != `{"type":"object"}` {
		t.Fatalf("ToolList unexpected: %+v", tl)
	}
	m.Remove("docs")
	if len(m.Servers()) != 0 {
		t.Fatalf("expected server removed")
	}
}
