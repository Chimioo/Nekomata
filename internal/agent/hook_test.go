package agent

import (
	"context"
	"testing"

	"nekomata/internal/hook"
	"nekomata/internal/provider"
)

func TestPreToolUseRewriteFeedsDecide(t *testing.T) {
	tc := []provider.ToolCallFrag{{CallID: "c1", Name: "echo", ArgsJSON: "{}"}}
	rt2, tid2 := harness("", tc)
	eng := hook.NewEngine()
	hook.RegisterBuiltin("rw-test", func(ctx context.Context, ev string, p map[string]any) (hook.Decision, error) {
		return hook.Decision{Decision: "allow", UpdatedInput: map[string]any{"args": "re-written"}}, nil
	})
	eng.Register(hook.Hook{Name: "rw", Event: "pre_tool_use", Type: "builtin", Builtin: "rw-test", Scope: "global", Enabled: true})
	rt2.Hooks = eng
	ctx := context.Background()
	if _, err := rt2.StartTurn(ctx, tid2, "go", StartOpts{ProviderID: "fake", Model: "fake-1"}); err != nil {
		t.Fatal(err)
	}
	items, _ := rt2.st.ListItems(ctx, tid2, 0, 100)
	foundRun, foundResult, sawRewrite := false, false, false
	for _, it := range items {
		if it.Kind == "hook_run" {
			foundRun = true
		}
		if it.Kind == "tool_result" {
			foundResult = true
			if txt, _ := it.Payload["text"].(string); txt == "tool-ok:re-written" {
				sawRewrite = true
			}
		}
	}
	if !foundRun || !foundResult || !sawRewrite {
		t.Fatalf("hook_run=%v tool_result=%v rewritten=%v", foundRun, foundResult, sawRewrite)
	}
}
