package mcp

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func idp(t *testing.T, deviceBody string, deviceStatus int, token func() (string, int)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("form: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/device"):
			if r.Form.Get("client_id") == "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_request"}`))
				return
			}
			w.WriteHeader(deviceStatus)
			_, _ = w.Write([]byte(deviceBody))
		case strings.HasSuffix(r.URL.Path, "/token"):
			body, status := token()
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestDeviceFlowStart(t *testing.T) {
	srv := idp(t, `{"device_code":"dev-1","user_code":"ABCD-1234","verification_uri":"https://auth.example/activate","verification_uri_complete":"https://auth.example/activate?c=ABCD-1234","expires_in":900}`, 200, nil)
	defer srv.Close()
	cfg := OAuthConfig{ClientID: "nekomata", Scopes: []string{"mcp.read"}, DeviceAuthURL: srv.URL + "/device", TokenURL: srv.URL + "/token"}
	dc, err := StartDeviceFlow(context.Background(), nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if dc.DeviceCode != "dev-1" || dc.UserCode != "ABCD-1234" || dc.IntervalSec != 5 {
		t.Fatalf("device code: %+v", dc)
	}
	if dc.VerificationCompleteURI != "https://auth.example/activate?c=ABCD-1234" {
		t.Fatalf("complete uri: %+v", dc)
	}
}

func TestDeviceFlowStartRejects(t *testing.T) {
	ctx := context.Background()
	if _, err := StartDeviceFlow(ctx, nil, OAuthConfig{}); err == nil {
		t.Fatal("missing client_id/token_url must fail")
	}
	if _, err := StartDeviceFlow(ctx, nil, OAuthConfig{ClientID: "x", TokenURL: "http://t"}); err == nil {
		t.Fatal("missing device_url must fail")
	}
	srv := idp(t, `{"error":"slow_down"}`, 400, nil)
	defer srv.Close()
	cfg := OAuthConfig{ClientID: "x", DeviceAuthURL: srv.URL + "/device", TokenURL: srv.URL + "/token"}
	if _, err := StartDeviceFlow(ctx, nil, cfg); err == nil {
		t.Fatal("http 400 must fail")
	}
	srv2 := idp(t, `{"device_code":"only"}`, 200, nil)
	defer srv2.Close()
	cfg2 := OAuthConfig{ClientID: "x", DeviceAuthURL: srv2.URL + "/device", TokenURL: srv2.URL + "/token"}
	if _, err := StartDeviceFlow(ctx, nil, cfg2); err == nil {
		t.Fatal("missing fields must fail")
	}
	srv3 := idp(t, `not json`, 200, nil)
	defer srv3.Close()
	cfg3 := OAuthConfig{ClientID: "x", DeviceAuthURL: srv3.URL + "/device", TokenURL: srv3.URL + "/token"}
	if _, err := StartDeviceFlow(ctx, nil, cfg3); err == nil {
		t.Fatal("malformed json must fail")
	}
}

func TestDevicePollSequences(t *testing.T) {
	ctx := context.Background()
	script := []struct {
		body   string
		status int
	}{
		{`{"error":"authorization_pending"}`, 400},
		{`{"error":"slow_down"}`, 400},
		{`{"access_token":"tok-1","token_type":"Bearer","expires_in":3600}`, 200},
	}
	i := 0
	srv := idp(t, ``, 200, func() (string, int) {
		s := script[i]
		i++
		return s.body, s.status
	})
	defer srv.Close()
	cfg := OAuthConfig{ClientID: "x", TokenURL: srv.URL + "/token"}
	if _, out, err := PollDeviceToken(ctx, nil, cfg, "dev-1"); err != nil || out != PollPending {
		t.Fatalf("pending: %v %v", out, err)
	}
	if _, out, err := PollDeviceToken(ctx, nil, cfg, "dev-1"); err != nil || out != PollSlowDown {
		t.Fatalf("slow_down: %v %v", out, err)
	}
	tok, out, err := PollDeviceToken(ctx, nil, cfg, "dev-1")
	if err != nil || out != PollAuthorized || tok.AccessToken != "tok-1" || tok.ExpiresInSec != 3600 {
		t.Fatalf("authorized: %+v %v %v", tok, out, err)
	}
	if tok.ObtainedAtMs == 0 {
		t.Fatal("obtained timestamp must be set")
	}
}

func TestDevicePollTerminal(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		body    string
		outcome PollOutcome
	}{
		{`{"error":"access_denied"}`, PollDenied},
		{`{"error":"expired_token"}`, PollExpired},
	} {
		srv := idp(t, ``, 200, func() (string, int) { return tc.body, 400 })
		cfg := OAuthConfig{ClientID: "x", TokenURL: srv.URL + "/token"}
		_, out, err := PollDeviceToken(ctx, nil, cfg, "dev-1")
		srv.Close()
		if err == nil || out != tc.outcome {
			t.Fatalf("%s: %v %v", tc.body, out, err)
		}
	}
	srv := idp(t, `{"error":"weird"}`, 400, func() (string, int) { return `{"error":"weird"}`, 400 })
	defer srv.Close()
	cfg := OAuthConfig{ClientID: "x", TokenURL: srv.URL + "/token"}
	if _, _, err := PollDeviceToken(ctx, nil, cfg, "dev-1"); err == nil {
		t.Fatal("unknown error must fail")
	}
	srv2 := idp(t, `{"no_token":"here"}`, 200, func() (string, int) { return `{"no_token":"here"}`, 200 })
	defer srv2.Close()
	cfg2 := OAuthConfig{ClientID: "x", TokenURL: srv2.URL + "/token"}
	if _, _, err := PollDeviceToken(ctx, nil, cfg2, "dev-1"); err == nil {
		t.Fatal("200 without access_token must fail")
	}
}

func TestExchangeCode(t *testing.T) {
	ctx := context.Background()
	srv := idp(t, ``, 200, func() (string, int) {
		return `{"access_token":"tok-9","refresh_token":"ref-9"}`, 200
	})
	defer srv.Close()
	cfg := OAuthConfig{ClientID: "x", TokenURL: srv.URL + "/token"}
	tok, err := ExchangeCode(ctx, nil, cfg, "auth-code-1", "https://app.local/cb")
	if err != nil || tok.AccessToken != "tok-9" || tok.RefreshToken != "ref-9" || tok.TokenType != "Bearer" {
		t.Fatalf("exchange: %+v %v", tok, err)
	}
	if _, err := ExchangeCode(ctx, nil, cfg, "", ""); err == nil {
		t.Fatal("missing code must fail")
	}
	srv2 := idp(t, ``, 200, func() (string, int) { return `{"error":"invalid_grant"}`, 400 })
	defer srv2.Close()
	cfg2 := OAuthConfig{ClientID: "x", TokenURL: srv2.URL + "/token"}
	if _, err := ExchangeCode(ctx, nil, cfg2, "stale", ""); err == nil {
		t.Fatal("invalid_grant must fail")
	}
}

func TestRefreshToken(t *testing.T) {
	ctx := context.Background()
	var sawGrant string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		sawGrant = r.Form.Get("grant_type")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"tok-2","refresh_token":"ref-2"}`))
	}))
	defer srv.Close()
	cfg := OAuthConfig{ClientID: "x", TokenURL: srv.URL + "/token"}
	tok, err := RefreshToken(ctx, nil, cfg, "ref-1")
	if err != nil || tok.AccessToken != "tok-2" || tok.RefreshToken != "ref-2" {
		t.Fatalf("refresh: %+v %v", tok, err)
	}
	if sawGrant != "refresh_token" {
		t.Fatalf("grant_type: %q", sawGrant)
	}
	if _, err := RefreshToken(ctx, nil, cfg, ""); err == nil {
		t.Fatal("missing refresh token must fail")
	}
	srv2 := idp(t, ``, 200, func() (string, int) { return `{"error":"invalid_grant"}`, 400 })
	defer srv2.Close()
	cfg2 := OAuthConfig{ClientID: "x", TokenURL: srv2.URL + "/token"}
	if _, err := RefreshToken(ctx, nil, cfg2, "stale"); err == nil {
		t.Fatal("revoked refresh token must fail")
	}
	srv3 := idp(t, ``, 200, func() (string, int) { return `not json`, 200 })
	defer srv3.Close()
	cfg3 := OAuthConfig{ClientID: "x", TokenURL: srv3.URL + "/token"}
	if _, err := RefreshToken(ctx, nil, cfg3, "ref-1"); err == nil {
		t.Fatal("malformed response must fail")
	}
}

func TestAutoRefreshOnUse(t *testing.T) {
	ctx := context.Background()
	newMgr := func() (*Manager, *int) {
		m := NewManager()
		m.Add(Server{
			ID: "s", Transport: "http", Enabled: true, Status: "ready",
			Auth: "oauth", OAuth: OAuthConfig{ClientID: "x"},
		}, &fullClient{tools: []ToolDef{{Name: "calc"}}})
		if err := m.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		if err := m.SetAuthHeader("s", "Bearer old"); err != nil {
			t.Fatal(err)
		}
		calls := 0
		m.RefreshFunc = func(context.Context, string, OAuthConfig) (Token, error) {
			calls++
			return Token{AccessToken: "tok-new", ExpiresInSec: 3600}, nil
		}
		return m, &calls
	}
	// Expired token triggers exactly one refresh; header and expiry rotate.
	m, calls := newMgr()
	m.NoteTokenExpiry("s", 1)
	out, err := m.Call(ctx, "mcp__s__calc", "{}")
	if err != nil || out != "ok:calc" {
		t.Fatalf("call: %q %v", out, err)
	}
	if *calls != 1 {
		t.Fatalf("expired token must refresh once, got %d", *calls)
	}
	srv, _ := m.GetServer("s")
	if srv.Headers["Authorization"] != "Bearer tok-new" {
		t.Fatalf("header: %+v", srv.Headers)
	}
	if exp, ok := m.TokenExpiry("s"); !ok || exp <= 0 {
		t.Fatalf("expiry must rotate: %d %v", exp, ok)
	}
	// Fresh token: no refresh. Cooldown also suppresses immediate repeats.
	out, err = m.Call(ctx, "mcp__s__calc", "{}")
	if err != nil || *calls != 1 {
		t.Fatalf("fresh token must not refresh: %q %v %d", out, err, *calls)
	}
	// Refresh failure keeps the old token and surfaces the tool result.
	m2, calls2 := newMgr()
	m2.RefreshFunc = func(context.Context, string, OAuthConfig) (Token, error) {
		*calls2++
		return Token{}, fmt.Errorf("idp down")
	}
	m2.NoteTokenExpiry("s", 1)
	if _, err := m2.Call(ctx, "mcp__s__calc", "{}"); err != nil {
		t.Fatalf("failed refresh must fall through to old token: %v", err)
	}
	if *calls2 != 1 {
		t.Fatalf("exactly one attempt: %d", *calls2)
	}
	if _, err := m2.Call(ctx, "mcp__s__calc", "{}"); err != nil {
		t.Fatal(err)
	}
	if *calls2 != 1 {
		t.Fatalf("cooldown must suppress repeats: %d", *calls2)
	}
	// Non-oauth servers and missing RefreshFunc never trigger.
	m3 := NewManager()
	m3.Add(Server{ID: "plain", Transport: "http", Enabled: true, Status: "ready"}, &fullClient{tools: []ToolDef{{Name: "calc"}}})
	_ = m3.Refresh(ctx)
	m3.NoteTokenExpiry("plain", 1)
	m3.RefreshFunc = func(context.Context, string, OAuthConfig) (Token, error) {
		t.Fatal("non-oauth server must not refresh")
		return Token{}, nil
	}
	if _, err := m3.Call(ctx, "mcp__plain__calc", "{}"); err != nil {
		t.Fatal(err)
	}
}
