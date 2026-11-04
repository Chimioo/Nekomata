package agent

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"nekomata/internal/config"
	"nekomata/internal/mcp"
	"nekomata/internal/provider"
)

type scriptOAuthDoer struct {
	fn func(*http.Request) (*http.Response, error)
}

func (s scriptOAuthDoer) Do(r *http.Request) (*http.Response, error) { return s.fn(r) }

func oauthJSON(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status, Body: io.NopCloser(strings.NewReader(body)),
		Header: make(http.Header),
	}
}

func oauthService(t *testing.T, doer mcp.HTTPDoer) *Service {
	t.Helper()
	rt, _ := makeRuntime(t, &provider.FakeProvider{Text: "done"}, nil)
	svc := NewService(rt)
	svc.Secrets = &config.SecretStore{Mem: map[string]string{}}
	svc.OAuthDoer = doer
	mgr := mcp.NewManager()
	mgr.Add(mcp.Server{
		ID: "s", Transport: "http", Enabled: true, Status: "ready", Auth: "oauth",
		OAuth: mcp.OAuthConfig{
			ClientID: "nekomata", DeviceAuthURL: "https://auth.ex/device",
			TokenURL: "https://auth.ex/token",
		},
	}, nil)
	svc.MCP = mgr
	return svc
}

func TestMCPOAuthStartEmitsEvent(t *testing.T) {
	svc := oauthService(t, scriptOAuthDoer{fn: func(r *http.Request) (*http.Response, error) {
		return oauthJSON(200, `{"device_code":"dev-1","user_code":"WXYZ-99","verification_uri":"https://auth.ex/go","expires_in":900}`), nil
	}})
	var events []map[string]any
	svc.Subscribe("t1", func(_ string, method string, params map[string]any) {
		if method == "mcp/oauth" {
			events = append(events, params)
		}
	})
	res, err := svc.MCPOAuthStart("s")
	if err != nil {
		t.Fatal(err)
	}
	if res["auth_url"] != "https://auth.ex/go" || res["fallback_code"] != "WXYZ-99" {
		t.Fatalf("start result: %+v", res)
	}
	if len(events) != 1 || events[0]["fallback_code"] != "WXYZ-99" {
		t.Fatalf("mcp/oauth event: %+v", events)
	}
	if _, ok := svc.MCP.OAuthPending("s"); !ok {
		t.Fatal("pending flow must be stored")
	}
	srv, _ := svc.MCP.GetServer("s")
	if srv.Status != "auth_required" {
		t.Fatalf("status: %s", srv.Status)
	}
	if _, err := svc.MCPOAuthStart("nope"); err == nil {
		t.Fatal("unknown server must error")
	}
}

func TestMCPOAuthCallbackDevicePoll(t *testing.T) {
	calls := 0
	svc := oauthService(t, scriptOAuthDoer{fn: func(r *http.Request) (*http.Response, error) {
		calls++
		_ = r.ParseForm()
		if strings.HasSuffix(r.URL.Path, "/device") {
			return oauthJSON(200, `{"device_code":"dev-1","user_code":"WXYZ-99","verification_uri":"https://auth.ex/go","expires_in":900,"interval":1000}`), nil
		}
		if calls == 2 {
			return oauthJSON(400, `{"error":"authorization_pending"}`), nil
		}
		return oauthJSON(200, `{"access_token":"tok-1","token_type":"Bearer"}`), nil
	}})
	if _, err := svc.MCPOAuthStart("s"); err != nil {
		t.Fatal(err)
	}
	// Pretend a poll just happened: the immediate retry must be locally
	// rate-limited without touching the IdP.
	svc.MCP.TouchOAuthPoll("s", 0, time.Now().UTC().UnixMilli())
	// Interval is 1000s: immediate poll must be locally rate-limited.
	res, err := svc.MCPOAuthCallback("s", "", "")
	if err != nil || res["status"] != "pending" {
		t.Fatalf("rate-limited poll: %+v %v", res, err)
	}
	if calls != 1 {
		t.Fatalf("rate-limited poll must not hit IdP, calls=%d", calls)
	}
	// Force the interval elapsed and complete.
	mgr := svc.MCP
	pend, _ := mgr.OAuthPending("s")
	pend.LastPollMs = 0
	pend.IntervalSec = 0
	mgr.SetOAuthPending(&pend)
	res, err = svc.MCPOAuthCallback("s", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if res["status"] != "pending" {
		t.Fatalf("first real poll pending: %+v", res)
	}
	res, err = svc.MCPOAuthCallback("s", "", "")
	if err != nil || res["status"] != "complete" {
		t.Fatalf("second poll completes: %+v %v", res, err)
	}
	if svc.Secrets.Mem["mcp:s"] != "tok-1" {
		t.Fatalf("token must land in secrets: %+v", svc.Secrets.Mem)
	}
	srv, _ := mgr.GetServer("s")
	if srv.Headers["Authorization"] != "Bearer tok-1" || srv.Status != "ready" {
		t.Fatalf("header+status: %+v %s", srv.Headers, srv.Status)
	}
	if _, ok := mgr.OAuthPending("s"); ok {
		t.Fatal("completed flow must clear pending")
	}
}

func TestMCPOAuthCallbackExchange(t *testing.T) {
	svc := oauthService(t, scriptOAuthDoer{fn: func(r *http.Request) (*http.Response, error) {
		return oauthJSON(200, `{"access_token":"tok-x","expires_in":3600}`), nil
	}})
	res, err := svc.MCPOAuthCallback("s", "auth-code-1", "state-1")
	if err != nil || res["status"] != "complete" {
		t.Fatalf("exchange: %+v %v", res, err)
	}
	if svc.Secrets.Mem["mcp:s"] != "tok-x" {
		t.Fatal("exchange token must be stored")
	}
	if _, ok := svc.MCP.TokenExpiry("s"); !ok {
		t.Fatal("exchange must track expiry")
	}
	if _, err := svc.MCPOAuthCallback("s", "", ""); err == nil {
		t.Fatal("callback without pending flow must error")
	}
}

func TestMCPOAuthRefresh(t *testing.T) {
	svc := oauthService(t, scriptOAuthDoer{fn: func(r *http.Request) (*http.Response, error) {
		return oauthJSON(200, `{"access_token":"tok-2","refresh_token":"ref-2"}`), nil
	}})
	svc.Secrets.Mem["mcp:s:refresh"] = "ref-1"
	var events int
	svc.Subscribe("t1", func(_ string, method string, _ map[string]any) {
		if method == "mcp/oauth" {
			events++
		}
	})
	res, err := svc.MCPOAuthRefresh("s")
	if err != nil || res["status"] != "complete" {
		t.Fatalf("refresh: %+v %v", res, err)
	}
	if svc.Secrets.Mem["mcp:s"] != "tok-2" || svc.Secrets.Mem["mcp:s:refresh"] != "ref-2" {
		t.Fatalf("rotated pair must replace stored pair: %+v", svc.Secrets.Mem)
	}
	mgr := svc.MCP
	srv, _ := mgr.GetServer("s")
	if srv.Headers["Authorization"] != "Bearer tok-2" || srv.Status != "ready" {
		t.Fatalf("header+status: %+v %s", srv.Headers, srv.Status)
	}
	if events != 1 {
		t.Fatalf("refresh must emit one mcp/oauth event, got %d", events)
	}
	// Missing stored refresh token errors without network use.
	delete(svc.Secrets.Mem, "mcp:s:refresh")
	if _, err := svc.MCPOAuthRefresh("s"); err == nil {
		t.Fatal("missing refresh token must error")
	}
	// Revoked refresh token clears the stored grant (access + refresh + expiry).
	svc.Secrets.Mem["mcp:s:refresh"] = "stale"
	svc.Secrets.Mem["mcp:s"] = "tok-stale"
	svc.Secrets.Mem["mcp:s:expires_at_ms"] = "123"
	svc.OAuthDoer = scriptOAuthDoer{fn: func(r *http.Request) (*http.Response, error) {
		return oauthJSON(400, `{"error":"invalid_grant"}`), nil
	}}
	if _, err := svc.MCPOAuthRefresh("s"); err == nil {
		t.Fatal("revoked refresh token must fail")
	}
	for _, k := range []string{"mcp:s", "mcp:s:refresh", "mcp:s:expires_at_ms"} {
		if _, ok := svc.Secrets.Mem[k]; ok {
			t.Fatalf("revoked grant must drop %s", k)
		}
	}
}

func TestMCPOAuthAutoRefreshOnAppCall(t *testing.T) {
	svc := oauthService(t, scriptOAuthDoer{fn: func(r *http.Request) (*http.Response, error) {
		t.Fatal("manual paths must not hit the IdP here")
		return oauthJSON(500, `{}`), nil
	}})
	mgr := svc.MCP
	mgr.Add(mcp.Server{
		ID: "t", Transport: "http", Enabled: true, Status: "ready", Auth: "oauth",
		OAuth: mcp.OAuthConfig{ClientID: "c"},
	}, &appFake{tools: []mcp.ToolDef{{Name: "calc"}}})
	if err := mgr.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := mgr.SetAuthHeader("t", "Bearer tok-old"); err != nil {
		t.Fatal(err)
	}
	// Expired token: the app call must transparently rotate first.
	mgr.NoteTokenExpiry("t", 1)
	refreshed := 0
	mgr.RefreshFunc = func(context.Context, string, mcp.OAuthConfig) (mcp.Token, error) {
		refreshed++
		return mcp.Token{AccessToken: "tok-fresh", ExpiresInSec: 3600}, nil
	}
	res, err := svc.MCPAppCall("t", "c1", "calc", "{}")
	if err != nil {
		t.Fatal(err)
	}
	if res["result"] != "ran:calc" || refreshed != 1 {
		t.Fatalf("rotated call: %+v refreshed=%d", res, refreshed)
	}
	srv, _ := mgr.GetServer("t")
	if srv.Headers["Authorization"] != "Bearer tok-fresh" {
		t.Fatalf("header: %+v", srv.Headers)
	}
	if exp, ok := mgr.TokenExpiry("t"); !ok || exp <= 0 {
		t.Fatalf("expiry must rotate: %d %v", exp, ok)
	}
}

func TestMCPOAuthNonOAuthServer(t *testing.T) {
	rt, _ := makeRuntime(t, &provider.FakeProvider{Text: "done"}, nil)
	svc := NewService(rt)
	mgr := mcp.NewManager()
	mgr.Add(mcp.Server{ID: "plain", Transport: "http", Enabled: true, Status: "ready"}, nil)
	svc.MCP = mgr
	if _, err := svc.MCPOAuthStart("plain"); err == nil {
		t.Fatal("non-oauth server without config must error")
	}
}
