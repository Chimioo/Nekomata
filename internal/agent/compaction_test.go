package agent

import (
	"context"
	"strings"
	"testing"

	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/hook"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

type tinyProvider struct{ *provider.FakeProvider }

func (p *tinyProvider) Capabilities(string) provider.ModelCaps {
	return provider.ModelCaps{Context: 100, MaxOutput: 16, ToolUse: true}
}
func (p *tinyProvider) Family() string { return "fake" }

type tinyHub struct{ p provider.Provider }

func (h *tinyHub) Get(_, _ string) (provider.Provider, error) { return h.p, nil }
func (h *tinyHub) List() []provider.Info                     { return []provider.Info{{ID: "fake", Models: []string{"m"}}} }

func compactHarness(t *testing.T, window int, sum func(ctx context.Context, in string) (string, []string, error)) (*Runtime, string) {
	t.Helper()
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	eng := ctxeng.New(st)
	eng.SetCompactOptions(ctxeng.CompactOptions{WindowTokens: window, Summarizer: sum})
	hub := &tinyHub{p: &tinyProvider{&provider.FakeProvider{Text: "done"}}}
	reg := tool.NewStatic([]tool.Tool{{Name: "echo", Description: "echo"}}, nil)
	rt := New(st, eng, hub, reg)
	rt.PermMode = "auto"
	return rt, tid
}

func TestPreCompactDenySkips(t *testing.T) {
	rt, tid := compactHarness(t, 10, func(ctx context.Context, in string) (string, []string, error) {
		return "sum", nil, nil
	})
	eng := hook.NewEngine()
	hook.RegisterBuiltin("compact-deny-test", func(ctx context.Context, ev string, p map[string]any) (hook.Decision, error) {
		return hook.Decision{Decision: "deny", Reason: "test deny"}, nil
	})
	eng.Register(hook.Hook{Name: "deny-compact", Event: "pre_compact", Type: "builtin", Builtin: "compact-deny-test", Scope: "global", Enabled: true})
	rt.Hooks = eng
	if _, err := rt.StartTurn(context.Background(), tid, "go", StartOpts{ProviderID: "fake", Model: "fake-1"}); err != nil {
		t.Fatal(err)
	}
	// A second turn is needed: a single in-flight turn has no cut point.
	if _, err := rt.StartTurn(context.Background(), tid, "go again", StartOpts{ProviderID: "fake", Model: "fake-1"}); err != nil {
		t.Fatal(err)
	}
	items, _ := rt.st.ListItems(context.Background(), tid, 0, 200)
	for _, it := range items {
		if it.Kind == "compaction" {
			t.Fatal("denied pre_compact must skip compaction")
		}
	}
}

func TestPostCompactFires(t *testing.T) {
	rt, tid := compactHarness(t, 10, func(ctx context.Context, in string) (string, []string, error) {
		return "sum", []string{"note-1"}, nil
	})
	eng := hook.NewEngine()
	hook.RegisterBuiltin("compact-allow-test", func(ctx context.Context, ev string, p map[string]any) (hook.Decision, error) {
		return hook.Decision{Decision: "allow"}, nil
	})
	eng.Register(hook.Hook{Name: "pre-c", Event: "pre_compact", Type: "builtin", Builtin: "compact-allow-test", Scope: "global", Enabled: true})
	eng.Register(hook.Hook{Name: "post-c", Event: "post_compact", Type: "builtin", Builtin: "compact-allow-test", Scope: "global", Enabled: true})
	rt.Hooks = eng
	if _, err := rt.StartTurn(context.Background(), tid, "go", StartOpts{ProviderID: "fake", Model: "fake-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.StartTurn(context.Background(), tid, "go again", StartOpts{ProviderID: "fake", Model: "fake-1"}); err != nil {
		t.Fatal(err)
	}
	items, _ := rt.st.ListItems(context.Background(), tid, 0, 200)
	var compacted, preRun, postRun bool
	for _, it := range items {
		switch it.Kind {
		case "compaction":
			compacted = true
		case "hook_run":
			if ev, _ := it.Payload["event"].(string); ev == "pre_compact" {
				preRun = true
			} else if ev == "post_compact" {
				postRun = true
			}
		}
	}
	if !compacted || !preRun || !postRun {
		t.Fatalf("compact=%v pre=%v post=%v", compacted, preRun, postRun)
	}
}

func TestCalibrationInTurnStats(t *testing.T) {
	rt, tid := compactHarness(t, 128000, func(ctx context.Context, in string) (string, []string, error) {
		return "sum", nil, nil
	})
	if _, err := rt.StartTurn(context.Background(), tid, "go", StartOpts{ProviderID: "fake", Model: "fake-1"}); err != nil {
		t.Fatal(err)
	}
	items, _ := rt.st.ListItems(context.Background(), tid, 0, 200)
	for _, it := range items {
		if it.Kind == "turn_stats" || it.Kind == "turn-stats" {
			if _, ok := it.Payload["calibration_error"]; !ok {
				t.Fatalf("turn_stats must carry calibration_error: %v", it.Payload)
			}
			return
		}
	}
	t.Fatal("turn_stats missing")
}

func TestCompactNowDeniedByHook(t *testing.T) {
	rt, tid := compactHarness(t, 128000, func(ctx context.Context, in string) (string, []string, error) {
		return "sum", nil, nil
	})
	eng := hook.NewEngine()
	hook.RegisterBuiltin("compact-deny-now", func(ctx context.Context, ev string, p map[string]any) (hook.Decision, error) {
		return hook.Decision{Decision: "deny", Reason: "no"}, nil
	})
	eng.Register(hook.Hook{Name: "deny-now", Event: "pre_compact", Type: "builtin", Builtin: "compact-deny-now", Scope: "global", Enabled: true})
	rt.Hooks = eng
	if _, err := rt.CompactNow(tid, ""); err == nil {
		t.Fatal("denied manual compact must fail")
	} else if !strings.Contains(err.Error(), "hook") {
		t.Fatalf("wrong error: %v", err)
	}
}
