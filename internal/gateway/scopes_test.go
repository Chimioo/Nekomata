package gateway

import (
	"context"
	"testing"

	"nekomata/api"
)

func TestScopeMatrix(t *testing.T) {
	cases := []struct {
		have   Scope
		method string
		want   bool
	}{
		{ScopeNone, "device/pair", true},
		{ScopeNone, "thread/list", false},
		{ScopeObserve, "thread/list", true},
		{ScopeObserve, "turn/start", false},
		{ScopeChat, "turn/start", true},
		{ScopeChat, "config/write", false},
		{ScopeAdmin, "config/write", true},
		{ScopeChat, "workspace/add", false},
		{ScopeAdmin, "workspace/add", true},
		{ScopeChat, "workspace/create", true},
		{ScopeChat, "executor/start", false},
		{ScopeExecProxy, "executor/start", true},
		{ScopeExecProxy, "thread/list", false},
	}
	for _, c := range cases {
		if got := authorize(c.have, c.method); got != c.want {
			t.Fatalf("authorize(%s,%s)=%v want %v", c.have, c.method, got, c.want)
		}
	}
}

// Regression: remote authenticate used to fall through the old prefix switch
// to the deny-side default (chat) and was rejected before Pairing could even
// run. The method contract now says none + auth-exempt.
func TestRemoteAuthenticateNotScopeDenied(t *testing.T) {
	gw := NewRemote(nil)
	_, rpcErr := gw.Dispatch(context.Background(), "c1", api.Request{
		JSONRPC: "2.0", ID: "1", Method: "authenticate", Params: map[string]any{},
	})
	if rpcErr != nil && rpcErr.Code == api.CodeScope {
		t.Fatalf("authenticate must pass scope, got %+v", rpcErr)
	}
}

func TestPreAuthContract(t *testing.T) {
	for _, m := range []string{"initialize", "authenticate/challenge", "authenticate", "system/info", "device/pair", "mcp/oauthCallback"} {
		if !authorize(ScopeNone, m) {
			t.Fatalf("%s must be reachable before auth", m)
		}
		if !api.IsAuthExempt(m) {
			t.Fatalf("%s must be marked AuthExempt in the contract", m)
		}
	}
	if authorize(ScopeNone, "thread/list") {
		t.Fatal("thread/list must require auth")
	}
	// A remote, unauthenticated connection must reach the public hello info
	// (Plan 01 §3.1) instead of getting a scope error.
	gw := NewRemote(stubCore{})
	if _, rpcErr := gw.Dispatch(context.Background(), "c1", api.Request{
		JSONRPC: "2.0", ID: "1", Method: "system/info", Params: map[string]any{},
	}); rpcErr != nil && rpcErr.Code == api.CodeScope {
		t.Fatalf("system/info must be pre-auth reachable, got %+v", rpcErr)
	}
}

func TestReadOnlyScopes(t *testing.T) {
	for _, m := range []string{"provider/list", "provider/models", "system/ping", "thread/detach"} {
		if !authorize(ScopeObserve, m) {
			t.Fatalf("%s should be observe-scoped", m)
		}
	}
	if authorize(ScopeChat, "device/confirm") {
		t.Fatal("device/confirm is the admin counterpart to device/pair")
	}
}

// Every whitelisted method must have metadata, and unknown methods retain the
// historical deny-side default.
func TestMethodContractCoverage(t *testing.T) {
	for _, m := range api.MethodWhitelist {
		spec, ok := api.MethodSpecFor(m)
		if !ok {
			t.Fatalf("method %s missing from api/methods.go", m)
		}
		if requiredScope(m) != Scope(spec.Scope) {
			t.Fatalf("%s scope drift: gateway=%s contract=%s", m, requiredScope(m), spec.Scope)
		}
	}
	if got := requiredScope("no/such-method"); got != ScopeChat {
		t.Fatalf("unknown method scope = %s, want chat", got)
	}
}

func TestRemoteDefaultDenied(t *testing.T) {
	svc := stubCore{}
	gw := NewRemote(svc)
	_, rpcErr := gw.Dispatch(context.Background(), "c1", api.Request{JSONRPC: "2.0", ID: "1", Method: "thread/list", Params: map[string]any{}})
	if rpcErr == nil || rpcErr.Code != api.CodeScope {
		t.Fatalf("expected scope error, got %+v", rpcErr)
	}
	// local bearer keeps admin default: existing behavior preserved
	local := New(svc)
	var audited []map[string]any
	local.Audit = func(r map[string]any) { audited = append(audited, r) }
	_, rpcErr = local.Dispatch(context.Background(), "c1", api.Request{JSONRPC: "2.0", ID: "1", Method: "thread/list", Params: map[string]any{}})
	if rpcErr != nil {
		t.Fatalf("local should allow: %+v", rpcErr)
	}
	if len(audited) != 1 || audited[0]["ok"] != true {
		t.Fatalf("audit missing: %+v", audited)
	}
}

func TestQueueBackpressure(t *testing.T) {
	q := &SessionQueue{}
	for i := 0; i < 64; i++ {
		if err := q.Push([]byte("{\"method\":\"turn/started\"}"), "turn/started"); err != nil {
			t.Fatalf("control %d should fit: %v", i, err)
		}
	}
	if err := q.Push([]byte("{\"method\":\"turn/started\"}"), "turn/started"); err == nil {
		t.Fatal("control overflow must error")
	}
	// data merges + drops oldest without error
	for i := 0; i < 300; i++ {
		_ = q.Push([]byte("{\"method\":\"item/delta\"}"), "item/delta")
	}
	if _, d := q.Len(); d > 256 {
		t.Fatalf("data quota exceeded: %d", d)
	}
	// control drains first
	f, ok := q.Pop()
	if !ok || !isControlMethod(lastMethod(f)) {
		t.Fatal("control must pop first")
	}
}

func TestAttachPagination(t *testing.T) {
	svc := stubCore{items: 5}
	gw := New(svc)
	res, rpcErr := gw.Dispatch(context.Background(), "c1", api.Request{
		JSONRPC: "2.0", ID: "1", Method: "thread/attach",
		Params: map[string]any{"thread_id": "th", "after_seq": float64(0), "limit": float64(2)},
	})
	if rpcErr != nil {
		t.Fatalf("attach: %+v", rpcErr)
	}
	ar := res.(api.AttachResult)
	if !ar.HasMore || ar.CaughtUp || ar.Replayed != 2 {
		t.Fatalf("page1 wrong: %+v", ar)
	}
	res2, _ := gw.Dispatch(context.Background(), "c1", api.Request{
		JSONRPC: "2.0", ID: "2", Method: "thread/attach",
		Params: map[string]any{"thread_id": "th", "after_seq": float64(2)},
	})
	ar2 := res2.(api.AttachResult)
	if !ar2.CaughtUp || ar2.Replayed != 3 {
		t.Fatalf("page2 wrong: %+v", ar2)
	}
}
