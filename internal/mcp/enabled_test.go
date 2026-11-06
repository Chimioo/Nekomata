package mcp

import (
	"context"
	"testing"
)

type enabledFake struct{ tools []ToolDef }

func (f *enabledFake) ListTools(ctx context.Context) ([]ToolDef, error) { return f.tools, nil }
func (f *enabledFake) CallTool(ctx context.Context, n, a string) (string, error) {
	return "ok", nil
}

func TestSetEnabledUnknown(t *testing.T) {
	m := NewManager()
	if err := m.SetEnabled(context.Background(), "nope", true); err == nil {
		t.Fatal("unknown server must fail")
	}
	if err := m.SetEnabled(context.Background(), "nope", false); err == nil {
		t.Fatal("unknown server must fail on disable too")
	}
}

func TestSetEnabledDisableLive(t *testing.T) {
	m := NewManager()
	m.Add(Server{ID: "s1", Enabled: true, Status: "ready"}, &enabledFake{
		tools: []ToolDef{{Name: "t1", Description: "d"}},
	})
	if err := m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(m.Tools()) != 1 {
		t.Fatalf("tools: %+v", m.Tools())
	}
	if err := m.SetEnabled(context.Background(), "s1", false); err != nil {
		t.Fatal(err)
	}
	if len(m.Tools()) != 0 {
		t.Fatalf("disabled server must vanish from tools: %+v", m.Tools())
	}
	m.mu.Lock()
	st := m.servers["s1"].Status
	_, hasClient := m.clients["s1"]
	m.mu.Unlock()
	if st != "disabled" || hasClient {
		t.Fatalf("disable must park status and drop client: %q client=%v", st, hasClient)
	}
}

func TestSetEnabledEnableExistingClient(t *testing.T) {
	m := NewManager()
	m.Add(Server{ID: "s1", Enabled: true, Status: "ready"}, &enabledFake{
		tools: []ToolDef{{Name: "t1", Description: "d"}},
	})
	// Disable first (drops the client), then re-enable: with no client the
	// manager must dial, which fails for a bogus command — without hanging.
	if err := m.SetEnabled(context.Background(), "s1", false); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled(context.Background(), "s1", true); err == nil {
		t.Fatal("enable without transport must fail (no command/url)")
	}
	m.mu.Lock()
	st := m.servers["s1"].Status
	m.mu.Unlock()
	if st != "failed" {
		t.Fatalf("failed dial must park failed status, got %q", st)
	}
}

func TestSetEnabledEnableKeepsClient(t *testing.T) {
	m := NewManager()
	m.Add(Server{ID: "s1", Enabled: false, Status: "disabled"}, &enabledFake{
		tools: []ToolDef{{Name: "t1", Description: "d"}},
	})
	// Client present but disabled: enabling must not dial, just refresh.
	if err := m.SetEnabled(context.Background(), "s1", true); err != nil {
		t.Fatalf("enable with client: %v", err)
	}
	if len(m.Tools()) != 1 {
		t.Fatalf("enabled server must serve tools: %+v", m.Tools())
	}
}
