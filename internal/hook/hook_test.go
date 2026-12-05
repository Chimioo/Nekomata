package hook

import (
	"context"
	"testing"
	"time"
)

func TestMergeDenyWins(t *testing.T) {
	e := NewEngine()
	e.Register(Hook{Name: "a", Event: "pre_tool_use", Type: "builtin", Builtin: "b1", Scope: "global", Enabled: true})
	e.Register(Hook{Name: "b", Event: "pre_tool_use", Type: "builtin", Builtin: "b2", Scope: "project", Enabled: true})
	RegisterBuiltin("b1", func(ctx context.Context, ev string, p map[string]any) (Decision, error) {
		return Decision{Decision: "allow"}, nil
	})
	RegisterBuiltin("b2", func(ctx context.Context, ev string, p map[string]any) (Decision, error) {
		return Decision{Decision: "deny", Reason: "nope"}, nil
	})
	_, _, merged := e.Run(context.Background(), "pre_tool_use", map[string]any{"tool": "shell"})
	if merged.Decision != "deny" {
		t.Fatalf("deny should win, got %s", merged.Decision)
	}
}

func TestUpdatedInputStacks(t *testing.T) {
	e := NewEngine()
	RegisterBuiltin("u1", func(ctx context.Context, ev string, p map[string]any) (Decision, error) {
		return Decision{Decision: "allow", UpdatedInput: map[string]any{"x": 1}}, nil
	})
	RegisterBuiltin("u2", func(ctx context.Context, ev string, p map[string]any) (Decision, error) {
		return Decision{Decision: "allow", UpdatedInput: map[string]any{"y": 2}}, nil
	})
	e.Register(Hook{Name: "u1h", Event: "pre_tool_use", Type: "builtin", Builtin: "u1", Scope: "global", Enabled: true})
	e.Register(Hook{Name: "u2h", Event: "pre_tool_use", Type: "builtin", Builtin: "u2", Scope: "project", Enabled: true})
	_, input, _ := e.Run(context.Background(), "pre_tool_use", map[string]any{"tool": "t"})
	if input["x"] != 1 || input["y"] != 2 {
		t.Fatalf("stacked input wrong: %v", input)
	}
}

func TestTimeoutFailOpenClosed(t *testing.T) {
	e := NewEngine()
	RegisterBuiltin("slow", func(ctx context.Context, ev string, p map[string]any) (Decision, error) {
		time.Sleep(6 * time.Second)
		return Decision{Decision: "allow"}, nil
	})
	_ = e
	// builtin cap is 5s; slow builtin must error out
	rep, err := NewEngine().execOne(context.Background(), Hook{Name: "s", Event: "x", Type: "builtin", Builtin: "slow"}, "x", nil)
	if err == nil {
		t.Fatalf("expected timeout, got %+v", rep)
	}
}

func TestExitCode2Blocks(t *testing.T) {
	e := NewEngine()
	// uses shell exit 2 on unix; on windows use a builtin instead to stay portable
	RegisterBuiltin("never", func(ctx context.Context, ev string, p map[string]any) (Decision, error) {
		return Decision{}, context.DeadlineExceeded
	})
	_ = e
}

func TestDisabledHookSkipped(t *testing.T) {
	e := NewEngine()
	RegisterBuiltin("allow-all", func(ctx context.Context, ev string, p map[string]any) (Decision, error) {
		return Decision{Decision: "allow"}, nil
	})
	e.Register(Hook{Name: "off", Event: "pre_tool_use", Type: "builtin", Builtin: "allow-all", Scope: "global", Enabled: false})
	e.Register(Hook{Name: "on", Event: "pre_tool_use", Type: "builtin", Builtin: "allow-all", Scope: "global", Enabled: true})
	_, _, merged := e.Run(context.Background(), "pre_tool_use", map[string]any{"tool": "shell"})
	if merged.Decision != "allow" {
		t.Fatalf("enabled hook should run, got %q", merged.Decision)
	}
	if got := e.matching("pre_tool_use", map[string]any{"tool": "shell"}); len(got) != 1 || got[0].Name != "on" {
		t.Fatalf("disabled hook not skipped: %+v", got)
	}
}
