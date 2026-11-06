package gateway

import (
	"context"
	"errors"
	"testing"
	"time"

	"nekomata/api"
)

func execReq(id, command string, extra map[string]any) api.Request {
	p := map[string]any{"command": command}
	for k, v := range extra {
		p[k] = v
	}
	return api.Request{JSONRPC: "2.0", ID: id, Method: "executor/run", Params: p}
}

// TestExecutorRunDisabled: without LocalRun the surface stays closed.
func TestExecutorRunDisabled(t *testing.T) {
	gw := New(stubCore{})
	_, rpcErr := gw.Dispatch(context.Background(), "c1", execReq("1", "echo hi", nil))
	if rpcErr == nil || rpcErr.Code != api.CodeBadMethod {
		t.Fatalf("disabled executor/run must be -32601, got %v", rpcErr)
	}
}

// TestExecutorRunDispatch: happy path, param validation, timeout mapping.
func TestExecutorRunDispatch(t *testing.T) {
	ctx := context.Background()

	gw := New(stubCore{})
	gw.LocalRun = func(ctx context.Context, command, cwd string, env []string, timeout time.Duration) (string, string, int, error) {
		if command == "boom" {
			return "", "", 0, errors.New("network: dial refused")
		}
		return "out:" + command + ":" + cwd, "e:" + lenToStr(len(env)), 3, nil
	}
	res, rpcErr := gw.Dispatch(ctx, "c1", execReq("1", "echo hi", map[string]any{"cwd": "/w", "env": []any{"A=1", "B=2"}}))
	if rpcErr != nil {
		t.Fatalf("run: %v", rpcErr)
	}
	m := res.(map[string]any)
	if m["stdout"] != "out:echo hi:/w" || m["stderr"] != "e:2" || m["exit_code"] != 3 {
		t.Fatalf("result: %+v", m)
	}

	// Empty command fails.
	if _, rpcErr := gw.Dispatch(ctx, "c1", execReq("2", "  ", nil)); rpcErr == nil || rpcErr.Code != api.CodeBadParams {
		t.Fatalf("empty command must be -32602, got %v", rpcErr)
	}
	// Env must be K=V strings.
	if _, rpcErr := gw.Dispatch(ctx, "c1", execReq("3", "echo", map[string]any{"env": []any{"NOEQUALS"}})); rpcErr == nil {
		t.Fatal("env without = must fail")
	}
	many := make([]any, 65)
	for i := range many {
		many[i] = "K=V"
	}
	if _, rpcErr := gw.Dispatch(ctx, "c1", execReq("4", "echo", map[string]any{"env": many})); rpcErr == nil {
		t.Fatal("65 env entries must fail")
	}
	// Backend errors surface mapped (network: -> -32006 provider/retryable).
	if _, rpcErr := gw.Dispatch(ctx, "c1", execReq("5", "boom", nil)); rpcErr == nil || rpcErr.Code != api.CodeProvider {
		t.Fatalf("backend error must map to provider code, got %v", rpcErr)
	}

	// Deadline becomes exit 124 with partial output, not an RPC error.
	gw2 := New(stubCore{})
	gw2.LocalRun = func(ctx context.Context, command, cwd string, env []string, timeout time.Duration) (string, string, int, error) {
		<-ctx.Done()
		return "partial", "", 124, ctx.Err()
	}
	res, rpcErr = gw2.Dispatch(ctx, "c1", execReq("6", "sleep", map[string]any{"timeout_ms": int64(50)}))
	if rpcErr != nil {
		t.Fatalf("timeout must complete as 124, got %v", rpcErr)
	}
	m = res.(map[string]any)
	if m["exit_code"] != 124 || m["stdout"] != "partial" {
		t.Fatalf("timeout result: %+v", m)
	}

	// Timeout clamps at 10 minutes.
	var gotTimeout time.Duration
	gw3 := New(stubCore{})
	gw3.LocalRun = func(ctx context.Context, command, cwd string, env []string, timeout time.Duration) (string, string, int, error) {
		gotTimeout = timeout
		return "", "", 0, nil
	}
	if _, rpcErr := gw3.Dispatch(ctx, "c1", execReq("7", "echo", map[string]any{"timeout_ms": int64(999999999)})); rpcErr != nil {
		t.Fatalf("clamped run: %v", rpcErr)
	}
	if gotTimeout != 10*time.Minute {
		t.Fatalf("timeout must clamp to 10m, got %s", gotTimeout)
	}
}

func lenToStr(n int) string {
	if n == 0 {
		return "0"
	}
	return string(rune('0' + n))
}

// TestExecutorScope: executor/* is exec-proxy exclusive (admin implies all).
func TestExecutorScope(t *testing.T) {
	if requiredScope("executor/run") != ScopeExecProxy {
		t.Fatal("executor/run must require exec-proxy")
	}
	if requiredScope("executor/list") == ScopeExecProxy {
		t.Fatal("executor/list stays observe (discovery without execution)")
	}
	if !authorize(ScopeAdmin, "executor/run") {
		t.Fatal("admin must imply executor/run")
	}
	if !authorize(ScopeExecProxy, "executor/run") {
		t.Fatal("exec-proxy must allow executor/run")
	}
	if authorize(ScopeChat, "executor/run") || authorize(ScopeObserve, "executor/run") {
		t.Fatal("chat/observe must not reach executor/run")
	}
	if authorize(ScopeExecProxy, "thread/list") {
		t.Fatal("exec-proxy must stay exclusive (no thread/list)")
	}
}
