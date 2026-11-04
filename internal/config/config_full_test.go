package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFullTOMLParse(t *testing.T) {
	content := `
version = 1
[providers.deepseek]
api_type = "openai-chat"
base_url = "https://api.deepseek.com"
[providers.deepseek.auth]
secret_ref = "secret://deepseek"
header = "Authorization"
scheme = "Bearer"
[providers.deepseek.compat]
max_tokens_field = "max_tokens"
parallel_tool_calls = false
strict_alternation = true
[providers.deepseek.headers]
X-Test = "{{env.NEKO_TEST}}"
[providers.deepseek.caps]
context = 64000
max_output = 8192
vision = false
tool_use = true
[providers.deepseek.models.deepseek-chat]
context = 64000
max_output = 4096

[mcp.servers.github]
transport = "http"
url = "https://mcp.example/v1"
enabled = true
approval = "ask"
tools.allow = ["get_*"]

[skills]
extra_roots = [".agents/skills"]
hot_reload = true

[[hooks]]
event = "pre_tool_use"
type = "command"
command = "./guard.sh"
matcher.tool = "shell"
timeout = "5s"
on_error = "fail_closed"

[[hooks]]
event = "notification"
type = "http"
url = "https://ntfy.example/nekomata"

[permissions]
mode = "ask"
unattended = "deny-all"
allow = ["read", "shell(git status*)"]
deny = ["read(~/.ssh/**)"]

[sandbox]
mode = "workspace-write"
net = "deny"

[memory.scopes.global]
read = true
write_mode = "review"
[memory.scopes.project]
read = true
write_mode = "auto"
[memory]
top_k = 8
inject_budget_tokens = 1200

[context]
compact_threshold = 0.75
keep_turns = 2
window_tokens = 64000

[server]
listen = "127.0.0.1:7790"
relay = "wss://relay.example/core"
relay_id = "core-1"

[privacy]
retain_requests = 10
ttl_days = 3
`
	p := writeTemp(t, "config.toml", content)
	cfg, err := LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	pcfg := cfg.Providers["deepseek"]
	if pcfg.APIType != "openai-chat" || pcfg.Auth.SecretRef != "secret://deepseek" {
		t.Fatalf("provider not parsed: %+v", pcfg)
	}
	if pcfg.Compat.MaxTokensField != "max_tokens" || !pcfg.Compat.StrictAlternation {
		t.Fatalf("compat not parsed: %+v", pcfg.Compat)
	}
	if pcfg.Caps == nil || pcfg.Caps.Context != 64000 {
		t.Fatalf("caps not parsed: %+v", pcfg.Caps)
	}
	if pcfg.Models["deepseek-chat"].MaxOutput != 4096 {
		t.Fatalf("models not parsed: %+v", pcfg.Models)
	}
	if cfg.MCP.Servers["github"].URL == "" || cfg.MCP.Servers["github"].Tools.Allow[0] != "get_*" {
		t.Fatalf("mcp not parsed: %+v", cfg.MCP.Servers["github"])
	}
	if len(cfg.Hooks) != 2 || cfg.Hooks[0].Matcher.Tool != "shell" || cfg.Hooks[0].Timeout != "5s" {
		t.Fatalf("hooks not parsed: %+v", cfg.Hooks)
	}
	if cfg.Memory.TopK != 8 || cfg.Memory.Scopes["global"].WriteMode != "review" {
		t.Fatalf("memory not parsed: %+v", cfg.Memory)
	}
	if cfg.Context.KeepTurns != 2 || cfg.Context.CompactThreshold != 0.75 {
		t.Fatalf("context not parsed: %+v", cfg.Context)
	}
	if cfg.Permissions.Unattended != "deny-all" || len(cfg.Permissions.Allow) != 2 {
		t.Fatalf("permissions not parsed: %+v", cfg.Permissions)
	}
	if cfg.Skills.ExtraRoots[0] != ".agents/skills" || cfg.Server.RelayID != "core-1" {
		t.Fatalf("skills/server not parsed")
	}
}

func TestLayerMergeAppendsPermissions(t *testing.T) {
	global := writeTemp(t, "global.toml", "[permissions]\nallow = [\"read\"]\n[sandbox]\nmode = \"workspace-write\"\n")
	project := writeTemp(t, "project.toml", "[permissions]\nallow_append = [\"shell(git status*)\"]\ndeny = [\"shell(rm -rf /*)\"]\n[sandbox]\nmode = \"read-only\"\n")
	cfg, err := LoadLayers(global, project)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Permissions.Allow) != 2 {
		t.Fatalf("allow append failed: %v", cfg.Permissions.Allow)
	}
	if cfg.Sandbox.Mode != "read-only" {
		t.Fatalf("scalar override failed: %s", cfg.Sandbox.Mode)
	}
	if len(cfg.Permissions.Deny) != 1 {
		t.Fatalf("deny not set")
	}
}

func TestValidateRejectsProtectedBodyMerge(t *testing.T) {
	c := Defaults()
	c.Providers["p"] = ProviderCfg{BodyMerge: map[string]any{"messages": []any{}}}
	if err := Validate(c); err == nil || !strings.Contains(err.Error(), "unsafe_override") {
		t.Fatalf("expected protected field error, got %v", err)
	}
	c.Providers["p"] = ProviderCfg{BodyMerge: map[string]any{"messages": []any{}}, UnsafeOverride: true}
	if err := Validate(c); err != nil {
		t.Fatal(err)
	}
}

func TestValidateMemoryScopesAndMCP(t *testing.T) {
	c := Defaults()
	c.Memory.Scopes["global"] = MemoryScopeCfg{WriteMode: "off"}
	normalize(&c)
	if c.Memory.Scopes["global"].Read {
		t.Fatal("write_mode=off must imply read=false")
	}
	c = Defaults()
	c.MCP.Servers["bad"] = MCPServer{URL: "x", Command: "y"}
	if err := Validate(c); err == nil {
		t.Fatal("url+command must be rejected")
	}
	c = Defaults()
	c.Hooks = []HookCfg{{Event: "pre_tool_use", Type: "http"}}
	if err := Validate(c); err == nil {
		t.Fatal("http hook without url must fail")
	}
}

func TestWritePatchRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := WritePatch(path, map[string]any{"providers": map[string]any{
		"p1": map[string]any{"api_type": "anthropic", "base_url": "https://x", "headers": map[string]any{"X-A": "1"}},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := WritePatch(path, map[string]any{"permissions": map[string]any{
		"allow_append": []any{"read"},
	}}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Providers["p1"].APIType != "anthropic" || cfg.Providers["p1"].Headers["X-A"] != "1" {
		t.Fatalf("roundtrip lost provider: %+v", cfg.Providers)
	}
	if len(cfg.Permissions.Allow) != 1 || cfg.Permissions.Allow[0] != "read" {
		t.Fatalf("allow append lost: %v", cfg.Permissions.Allow)
	}
}

func TestSchemaContainsSections(t *testing.T) {
	s := Schema()
	props, ok := s["properties"].(map[string]any)
	if !ok {
		t.Fatal("schema has no properties")
	}
	for _, k := range []string{"providers", "permissions", "memory", "context", "server"} {
		if _, ok := props[k]; !ok {
			t.Fatalf("schema missing %s", k)
		}
	}
}

func TestSecretsTemplates(t *testing.T) {
	s := &SecretStore{Mem: map[string]string{"A": "vv"}}
	out := ExpandTemplate("k={{secret.A}} t={{thread.id}} e={{env.NEKO_MISSING}}", s, "th1")
	if out != "k=vv t=th1 e={{env.NEKO_MISSING}}" {
		t.Fatalf("got %q", out)
	}
}
