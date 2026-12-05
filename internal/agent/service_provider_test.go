package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nekomata/internal/config"
	"nekomata/internal/ctxeng"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

func providerTestService(t *testing.T) (*Service, string) {
	t.Helper()
	dir := t.TempDir()
	global := filepath.Join(dir, "config.toml")
	cfgSvc, err := config.NewService(global, "")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	rt := New(st, ctxeng.New(st), provider.NewHub(), tool.NewStatic(nil, nil))
	svc := NewService(rt)
	svc.Cfg = cfgSvc
	svc.Secrets = &config.SecretStore{Dir: filepath.Join(dir, "secrets"), Mem: map[string]string{}}
	return svc, global
}

func TestToProviderConfigMapping(t *testing.T) {
	vision := true
	pc := config.ProviderCfg{
		APIType: "openai-chat", BaseURL: "https://api.example.com/v1",
		FullURL: true, UserAgent: "ua-1",
		Headers: map[string]string{"X-A": "1"},
		Auth:    config.AuthCfg{SecretRef: "secret://p1", Header: "Authorization", Scheme: "Bearer"},
		Models: map[string]config.ModelOverride{
			"m1": {Context: 64000, Vision: &vision, ReasoningLevel: "high"},
		},
	}
	secrets := &config.SecretStore{Mem: map[string]string{"p1": "sk-1"}}
	got := ToProviderConfig("p1", pc, secrets)
	if !got.FullURL {
		t.Fatal("FullURL must pass through")
	}
	if got.Headers["User-Agent"] != "ua-1" {
		t.Fatalf("user agent header: %+v", got.Headers)
	}
	// Secret moves into the Authorization header (write-only API key pattern).
	if got.Headers["Authorization"] != "Bearer sk-1" {
		t.Fatalf("auth header: %+v", got.Headers)
	}
	m, ok := got.PerModel["m1"]
	if !ok || m.Context != 64000 || !m.Vision {
		t.Fatalf("per-model caps: %+v %v", m, ok)
	}
	if !m.ToolUse {
		t.Fatal("per-model caps must inherit tool_use=true")
	}
	// ReasoningLevel is UI metadata only: reasoning bool unset stays false here
	// (the adapter default applies at runtime).
	if m.Reasoning {
		t.Fatal("reasoning must stay false without an explicit override")
	}
}

func TestValidateProviderSave(t *testing.T) {
	good := map[string]any{
		"api_type": "openai-responses", "base_url": "https://api.example.com/v1",
		"models": map[string]any{"m1": map[string]any{}},
	}
	if err := validateProviderSave("my-prov_1", good); err != nil {
		t.Fatal(err)
	}
	for name, patch := range map[string]map[string]any{
		"bad id":       {"api_type": "openai-chat", "base_url": "https://x/v1", "models": map[string]any{"m": map[string]any{}}},
		"bad api_type": {"api_type": "nope", "base_url": "https://x/v1", "models": map[string]any{"m": map[string]any{}}},
		"bad url":      {"api_type": "openai-chat", "base_url": "ftp://x", "models": map[string]any{"m": map[string]any{}}},
		"no models":    {"api_type": "openai-chat", "base_url": "https://x/v1"},
	} {
		id := "p1"
		if name == "bad id" {
			id = "bad id!"
		}
		if err := validateProviderSave(id, patch); err == nil {
			t.Fatalf("%s must fail validation", name)
		}
	}
}

func TestProviderSaveDeleteRoundTrip(t *testing.T) {
	svc, global := providerTestService(t)
	patch := map[string]any{
		"display_name": "My Prov", "remark": "r", "homepage": "https://ex.example",
		"api_type": "openai-chat", "base_url": "https://api.example.com/v1",
		"full_url": true, "user_agent": "ua-1",
		"headers":    map[string]any{"X-A": "1"},
		"body_merge": map[string]any{"temperature": 0.2},
		"models": map[string]any{
			"m1": map[string]any{"display_name": "M One", "context": 64000, "reasoning_level": "high"},
		},
	}
	if _, err := svc.ProviderSave("myprov", patch); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadFile(global)
	if err != nil {
		t.Fatal(err)
	}
	pc := cfg.Providers["myprov"]
	if pc.DisplayName != "My Prov" || pc.Remark != "r" || !pc.FullURL || pc.UserAgent != "ua-1" {
		t.Fatalf("provider metadata lost: %+v", pc)
	}
	if pc.Models["m1"].Context != 64000 || pc.Models["m1"].ReasoningLevel != "high" {
		t.Fatalf("model metadata lost: %+v", pc.Models)
	}
	// Hub hot-reloaded without restart.
	found := false
	for _, in := range svc.R.hub.List() {
		if in.ID == "myprov" {
			found = true
			if len(in.Models) != 1 || in.Models[0] != "m1" {
				t.Fatalf("hub models: %+v", in.Models)
			}
		}
	}
	if !found {
		t.Fatal("hub missing saved provider")
	}
	// Secret persists to disk (0600) and takes effect on next boot.
	if err := svc.ProviderSetSecret("myprov", "sk-1", true); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(svc.Secrets.Dir, "myprov"))
	if err != nil || string(raw) != "sk-1" {
		t.Fatalf("secret file: %q %v", string(raw), err)
	}
	// Delete removes the file entry and the hub entry.
	if _, err := svc.ProviderDelete("myprov"); err != nil {
		t.Fatal(err)
	}
	cfg, err = config.LoadFile(global)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Providers["myprov"]; ok {
		t.Fatal("provider must be gone from file")
	}
	for _, in := range svc.R.hub.List() {
		if in.ID == "myprov" {
			t.Fatal("provider must be gone from hub")
		}
	}
	// Idempotent delete + bad ids.
	if _, err := svc.ProviderDelete("myprov"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ProviderDelete("bad id!"); err == nil {
		t.Fatal("bad id must fail")
	}
}

func TestProviderFetchModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"b"},{"id":"a"}]}`))
	}))
	defer srv.Close()

	svc, _ := providerTestService(t)
	res, err := svc.ProviderFetchModels("", srv.URL, "sk-1", "openai-chat")
	if err != nil {
		t.Fatal(err)
	}
	models, _ := res["models"].([]string)
	if len(models) != 2 || models[0] != "a" || models[1] != "b" {
		t.Fatalf("sorted models: %+v", res)
	}
	if _, err := svc.ProviderFetchModels("", srv.URL, "sk-1", "anthropic"); err == nil {
		t.Fatal("anthropic discovery must fail")
	}
	if _, err := svc.ProviderFetchModels("", srv.URL, "wrong", "openai-chat"); err == nil {
		t.Fatal("bad key must fail")
	}
	_ = context.Background
}


func TestProviderFetchModelsAllowPrivate(t *testing.T) {
	svc, _ := providerTestService(t)
	// Private LAN IP is denied by default (SSRF protection).
	if _, err := svc.ProviderFetchModelsWithOpts("", "http://10.0.0.1:8080/v1", "k", "openai-chat", false); err == nil {
		t.Fatal("expected private IP to be denied when allowPrivate=false")
	}
	// When allowPrivate=true, SSRF guard is bypassed (request fails on dial, not SSRF).
	_, err := svc.ProviderFetchModelsWithOpts("", "http://127.0.0.1:1/v1", "k", "openai-chat", true)
	if err == nil || strings.Contains(err.Error(), "SSRF") {
		t.Fatalf("expected non-SSRF error when allowPrivate=true, got %v", err)
	}
}
