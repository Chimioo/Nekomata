package gateway

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"nekomata/api"
)

func initReq(token string) api.Request {
	p := map[string]any{}
	if token != "" {
		p["bootstrap_token"] = token
	}
	return api.Request{JSONRPC: "2.0", ID: "1", Method: "initialize", Params: p}
}

// TestBootstrapDisabledDefault: empty token changes nothing (desktop).
func TestBootstrapDisabledDefault(t *testing.T) {
	gw := New(nil)
	if _, rpcErr := gw.Dispatch(context.Background(), "c1",
		api.Request{JSONRPC: "2.0", ID: "1", Method: "initialize"}); rpcErr != nil {
		t.Fatalf("initialize without token must pass when unset: %v", rpcErr)
	}
	if _, rpcErr := gw.Dispatch(context.Background(), "c1",
		api.Request{JSONRPC: "2.0", ID: "2", Method: "system/ping"}); rpcErr != nil {
		t.Fatalf("follow-up without token must pass when unset: %v", rpcErr)
	}
}

// TestBootstrapGate: missing/wrong token fails closed, exact token opens
// exactly one connection, and RemoveConn forgets it.
func TestBootstrapGate(t *testing.T) {
	ctx := context.Background()
	newGW := func() *Server {
		gw := New(nil)
		gw.SetBootstrapToken("per-boot-secret")
		return gw
	}

	// Missing token on initialize.
	gw := newGW()
	if _, rpcErr := gw.Dispatch(ctx, "c1", initReq("")); rpcErr == nil || rpcErr.Code != api.CodeAuth {
		t.Fatalf("missing token must be auth error, got %v", rpcErr)
	}
	// Wrong token.
	if _, rpcErr := gw.Dispatch(ctx, "c1", initReq("wrong")); rpcErr == nil || rpcErr.Code != api.CodeAuth {
		t.Fatalf("wrong token must be auth error, got %v", rpcErr)
	}
	// Methods before any accepted initialize are blocked too.
	if _, rpcErr := gw.Dispatch(ctx, "c1",
		api.Request{JSONRPC: "2.0", ID: "2", Method: "system/ping"}); rpcErr == nil {
		t.Fatal("pre-initialize method must be blocked while gated")
	}
	// Exact token opens c1 only.
	if _, rpcErr := gw.Dispatch(ctx, "c1", initReq("per-boot-secret")); rpcErr != nil {
		t.Fatalf("exact token must pass: %v", rpcErr)
	}
	if _, rpcErr := gw.Dispatch(ctx, "c1",
		api.Request{JSONRPC: "2.0", ID: "3", Method: "system/ping"}); rpcErr != nil {
		t.Fatalf("post-initialize method must pass: %v", rpcErr)
	}
	// c2 is still gated (per-connection state).
	if _, rpcErr := gw.Dispatch(ctx, "c2",
		api.Request{JSONRPC: "2.0", ID: "1", Method: "system/ping"}); rpcErr == nil {
		t.Fatal("second connection must stay gated")
	}
	// Reconnect forgets: RemoveConn clears, re-present required.
	gw.RemoveConn("c1")
	if _, rpcErr := gw.Dispatch(ctx, "c1",
		api.Request{JSONRPC: "2.0", ID: "4", Method: "system/ping"}); rpcErr == nil {
		t.Fatal("method after reconnect must be blocked until re-present")
	}
	if _, rpcErr := gw.Dispatch(ctx, "c1", initReq("per-boot-secret")); rpcErr != nil {
		t.Fatalf("re-present must pass: %v", rpcErr)
	}
}

// TestBootstrapNeverLogged: the token must not appear in audit records or
// error strings, on either the accept or the reject path.
func TestBootstrapNeverLogged(t *testing.T) {
	ctx := context.Background()
	const tok = "per-boot-secret-value"
	var recs []map[string]any
	gw := New(nil)
	gw.SetBootstrapToken(tok)
	gw.Audit = func(rec map[string]any) { recs = append(recs, rec) }

	_, rejErr := gw.Dispatch(ctx, "c1", initReq("wrong-guess"))
	if rejErr == nil {
		t.Fatal("wrong token must fail")
	}
	if _, rpcErr := gw.Dispatch(ctx, "c2", initReq(tok)); rpcErr != nil {
		t.Fatalf("exact token must pass: %v", rpcErr)
	}
	if strings.Contains(rejErr.Message, tok) || strings.Contains(rejErr.Message, "wrong-guess") {
		t.Fatalf("error must not echo secrets: %q", rejErr.Message)
	}
	for _, rec := range recs {
		blob, _ := json.Marshal(rec)
		blobStr := string(blob)
		if strings.Contains(blobStr, tok) || strings.Contains(blobStr, "wrong-guess") {
			t.Fatalf("audit must not carry the token: %s", blobStr)
		}
		if rec["method"] == "initialize" {
			if _, hasParams := rec["params"]; hasParams {
				t.Fatalf("token-bearing initialize must skip params in audit: %v", rec)
			}
		}
	}
}
