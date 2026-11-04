package config

import (
	"os"
	"path/filepath"
	"testing"
)

func writeCfg(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMCPOAuthParse(t *testing.T) {
	p := writeCfg(t, `
[mcp.servers.docs]
transport = "http"
url = "https://mcp.example/rpc"
auth = "oauth"
[mcp.servers.docs.oauth]
client_id = "nekomata"
device_url = "https://auth.example/device"
token_url = "https://auth.example/token"
auth_url = "https://auth.example/authorize"
scopes = ["mcp.read", "mcp.write"]
`)
	cfg, err := LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.MCP.Servers["docs"]
	if s.OAuth.ClientID != "nekomata" || s.OAuth.TokenURL != "https://auth.example/token" {
		t.Fatalf("oauth not parsed: %+v", s.OAuth)
	}
	if len(s.OAuth.Scopes) != 2 || s.OAuth.DeviceURL == "" || s.OAuth.AuthURL == "" {
		t.Fatalf("oauth fields: %+v", s.OAuth)
	}
	if err := Validate(cfg); err != nil {
		t.Fatalf("valid oauth config rejected: %v", err)
	}
}

func TestMCPOAuthMerge(t *testing.T) {
	g := writeCfg(t, `
[mcp.servers.docs]
transport = "http"
url = "https://mcp.example/rpc"
auth = "oauth"
[mcp.servers.docs.oauth]
client_id = "nekomata"
token_url = "https://auth.example/token"
`)
	p := writeCfg(t, `
[mcp.servers.docs.oauth]
scopes = ["mcp.read"]
`)
	cfg, err := LoadLayers(g, p)
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.MCP.Servers["docs"]
	if s.OAuth.ClientID != "nekomata" || len(s.OAuth.Scopes) != 1 {
		t.Fatalf("oauth merge: %+v", s.OAuth)
	}
}

func TestMCPOAuthValidation(t *testing.T) {
	cases := []struct {
		name    string
		content string
		wantErr bool
	}{
		{"ok", `
[mcp.servers.docs]
transport = "http"
url = "https://mcp.example/rpc"
auth = "oauth"
[mcp.servers.docs.oauth]
client_id = "c"
token_url = "https://a/t"
`, false},
		{"missing-client", `
[mcp.servers.docs]
transport = "http"
url = "https://mcp.example/rpc"
auth = "oauth"
[mcp.servers.docs.oauth]
token_url = "https://a/t"
`, true},
		{"missing-token", `
[mcp.servers.docs]
transport = "http"
url = "https://mcp.example/rpc"
auth = "oauth"
[mcp.servers.docs.oauth]
client_id = "c"
`, true},
		{"stdio-oauth", `
[mcp.servers.docs]
transport = "stdio"
command = "/bin/x"
auth = "oauth"
[mcp.servers.docs.oauth]
client_id = "c"
token_url = "https://a/t"
`, true},
		{"bad-auth", `
[mcp.servers.docs]
transport = "http"
url = "https://mcp.example/rpc"
auth = "token"
`, true},
		{"bearer-ok", `
[mcp.servers.docs]
transport = "http"
url = "https://mcp.example/rpc"
auth = "bearer"
`, false},
	}
	for _, tc := range cases {
		cfg, err := LoadFile(writeCfg(t, tc.content))
		if err != nil {
			if !tc.wantErr {
				t.Fatalf("%s: load: %v", tc.name, err)
			}
			continue
		}
		if err := Validate(cfg); (err != nil) != tc.wantErr {
			t.Fatalf("%s: wantErr=%v got %v", tc.name, tc.wantErr, err)
		}
	}
}
