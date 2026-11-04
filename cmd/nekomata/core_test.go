package main

import (
	"testing"
	"time"

	"nekomata/internal/config"
	"nekomata/internal/mcp"
)

func TestRehydrateOAuthTokens(t *testing.T) {
	mgr := mcp.NewManager()
	mgr.Add(mcp.Server{ID: "s", Transport: "http", Enabled: true, Status: "ready"}, nil)
	mgr.Add(mcp.Server{ID: "plain", Transport: "http", Enabled: true, Status: "ready"}, nil)
	future := time.Now().UTC().UnixMilli() + 3600*1000
	secrets := &config.SecretStore{Mem: map[string]string{
		"mcp:s":               "tok-file",
		"mcp:s:refresh":       "ref-file",
		"mcp:s:expires_at_ms": itoa64(future),
	}}
	rehydrateOAuthTokens(mgr, secrets)
	srv, _ := mgr.GetServer("s")
	if srv.Headers["Authorization"] != "Bearer tok-file" {
		t.Fatalf("headers: %+v", srv.Headers)
	}
	if exp, ok := mgr.TokenExpiry("s"); !ok || exp != future {
		t.Fatalf("expiry: %d %v", exp, ok)
	}
	// Unknown servers and missing tokens are skipped, never fatal.
	srv2, _ := mgr.GetServer("plain")
	if _, ok := srv2.Headers["Authorization"]; ok {
		t.Fatal("plain server must stay untouched")
	}
	rehydrateOAuthTokens(nil, nil)
	rehydrateOAuthTokens(mgr, nil)
}

func TestRehydrateOAuthTokensMalformed(t *testing.T) {
	mgr := mcp.NewManager()
	mgr.Add(mcp.Server{ID: "s", Transport: "http", Enabled: true, Status: "ready"}, nil)
	secrets := &config.SecretStore{Mem: map[string]string{
		"mcp:s":               "tok-file",
		"mcp:s:expires_at_ms": "not-a-number",
	}}
	rehydrateOAuthTokens(mgr, secrets)
	srv, _ := mgr.GetServer("s")
	if srv.Headers["Authorization"] != "Bearer tok-file" {
		t.Fatalf("header must still wire: %+v", srv.Headers)
	}
	if _, ok := mgr.TokenExpiry("s"); ok {
		t.Fatal("malformed expiry must not track")
	}
}

func itoa64(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
