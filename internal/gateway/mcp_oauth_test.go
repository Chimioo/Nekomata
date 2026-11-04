package gateway

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"nekomata/api"
	"nekomata/internal/agent"
	"nekomata/internal/config"
	"nekomata/internal/ctxeng"
	"nekomata/internal/mcp"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

type oauthDoer struct {
	fn func(*http.Request) (*http.Response, error)
}

func (d oauthDoer) Do(r *http.Request) (*http.Response, error) { return d.fn(r) }

func oauthResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status, Body: io.NopCloser(strings.NewReader(body)),
		Header: make(http.Header),
	}
}

func setupOAuthGW(t *testing.T, doer mcp.HTTPDoer) *Server {
	t.Helper()
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	eng := ctxeng.New(st)
	hub := &provider.FakeHub{P: &provider.FakeProvider{Text: "hi"}}
	rt := agent.New(st, eng, hub, tool.NewStatic(nil, nil))
	svc := agent.NewService(rt)
	svc.OAuthDoer = doer
	mgr := mcp.NewManager()
	mgr.Add(mcp.Server{
		ID: "s", Transport: "http", Enabled: true, Status: "ready", Auth: "oauth",
		OAuth: mcp.OAuthConfig{ClientID: "c", DeviceAuthURL: "https://a/device", TokenURL: "https://a/token"},
	}, nil)
	svc.MCP = mgr
	return New(svc)
}

func TestNMPOAuthStartAndCallback(t *testing.T) {
	calls := 0
	gw := setupOAuthGW(t, oauthDoer{fn: func(r *http.Request) (*http.Response, error) {
		calls++
		_ = r.ParseForm()
		if strings.HasSuffix(r.URL.Path, "/device") {
			return oauthResp(200, `{"device_code":"dev-1","user_code":"U-1","verification_uri":"https://a/go","expires_in":900,"interval":3600}`), nil
		}
		if calls == 2 {
			return oauthResp(400, `{"error":"authorization_pending"}`), nil
		}
		return oauthResp(200, `{"access_token":"tok-1"}`), nil
	}})
	ctx := context.Background()
	call := func(method string, params map[string]any) (any, *api.RPCError) {
		return gw.Dispatch(ctx, "c1", api.Request{JSONRPC: "2.0", ID: "1", Method: method, Params: params})
	}
	res, rpcErr := call("mcp/oauth_start", map[string]any{"server": "s"})
	if rpcErr != nil {
		t.Fatalf("oauth_start: %v", rpcErr)
	}
	m := res.(map[string]any)
	if m["auth_url"] != "https://a/go" || m["fallback_code"] != "U-1" {
		t.Fatalf("oauth_start: %+v", m)
	}
	// Pretend a poll just happened: the immediate retry must be locally
	// rate-limited without touching the IdP.
	svc := gw.core.(*agent.Service)
	svc.MCP.TouchOAuthPoll("s", 0, time.Now().UTC().UnixMilli())
	res, rpcErr = call("mcp/oauthCallback", map[string]any{"server": "s"})
	if rpcErr != nil {
		t.Fatalf("callback poll: %v", rpcErr)
	}
	got := res.(map[string]any)
	if got["status"] != "pending" || got["retry_after_ms"] == nil {
		t.Fatalf("interval must rate-limit the poll: %+v", got)
	}
	if calls != 1 {
		t.Fatalf("rate-limited poll must not hit IdP, calls=%d", calls)
	}
	if _, rpcErr := call("mcp/oauthCallback", map[string]any{"server": "nope"}); rpcErr == nil {
		t.Fatal("unknown server must error")
	}
}

func TestNMPOAuthRefresh(t *testing.T) {
	gw := setupOAuthGW(t, oauthDoer{fn: func(r *http.Request) (*http.Response, error) {
		return oauthResp(200, `{"access_token":"tok-9","refresh_token":"ref-9"}`), nil
	}})
	ctx := context.Background()
	// Seed the stored refresh token the way a completed flow would.
	svc := gw.core.(*agent.Service)
	if svc.Secrets == nil {
		svc.Secrets = &config.SecretStore{Mem: map[string]string{}}
	}
	svc.Secrets.Mem["mcp:s:refresh"] = "ref-0"
	res, rpcErr := gw.Dispatch(ctx, "c1", api.Request{
		JSONRPC: "2.0", ID: "1", Method: "mcp/oauth_refresh",
		Params: map[string]any{"server": "s"},
	})
	if rpcErr != nil {
		t.Fatalf("oauth_refresh: %v", rpcErr)
	}
	if res.(map[string]any)["status"] != "complete" {
		t.Fatalf("refresh result: %+v", res)
	}
	if svc.Secrets.Mem["mcp:s"] != "tok-9" {
		t.Fatalf("rotated token must be stored: %+v", svc.Secrets.Mem)
	}
	remote := NewRemote(gw.core)
	remote.SetScope("obs", ScopeObserve)
	if _, rpcErr := remote.Dispatch(ctx, "obs", api.Request{
		JSONRPC: "2.0", ID: "2", Method: "mcp/oauth_refresh",
		Params: map[string]any{"server": "s"},
	}); rpcErr == nil || rpcErr.Code != api.CodeScope {
		t.Fatalf("oauth_refresh must be admin-gated: %+v", rpcErr)
	}
}

func TestNMPOAuthScopes(t *testing.T) {
	if got := requiredScope("mcp/oauth_start"); got != ScopeAdmin {
		t.Fatalf("oauth_start must be admin, got %s", got)
	}
	if got := requiredScope("mcp/oauth_refresh"); got != ScopeAdmin {
		t.Fatalf("oauth_refresh must be admin, got %s", got)
	}
	if got := requiredScope("mcp/oauthCallback"); got != ScopeNone {
		t.Fatalf("oauthCallback must stay none-exempt, got %s", got)
	}
	gw := setupOAuthGW(t, oauthDoer{fn: func(*http.Request) (*http.Response, error) {
		return oauthResp(200, `{"device_code":"d","user_code":"u","verification_uri":"https://a/go","expires_in":900}`), nil
	}})
	remote := NewRemote(gw.core)
	remote.SetScope("obs", ScopeObserve)
	if _, rpcErr := remote.Dispatch(context.Background(), "obs", api.Request{JSONRPC: "2.0", ID: "1", Method: "mcp/oauth_start", Params: map[string]any{}}); rpcErr == nil || rpcErr.Code != api.CodeScope {
		t.Fatalf("oauth_start must be admin-gated: %+v", rpcErr)
	}
	if _, rpcErr := remote.Dispatch(context.Background(), "anon", api.Request{JSONRPC: "2.0", ID: "2", Method: "mcp/oauthCallback", Params: map[string]any{"server": "s"}}); rpcErr != nil && rpcErr.Code == api.CodeScope {
		t.Fatalf("oauthCallback must not be scope-gated: %+v", rpcErr)
	}
}
