package config

import (
	"path/filepath"
	"testing"
)

func TestWriteProviderReplaceAndDelete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	first := map[string]any{
		"display_name": "P1", "remark": "r", "homepage": "https://ex.example",
		"api_type": "openai-chat", "base_url": "https://a.example/v1",
		"full_url": true, "user_agent": "ua-1",
		"headers":    map[string]any{"X-A": "1"},
		"body_merge": map[string]any{"temperature": 0.2},
		"models": map[string]any{
			"m1": map[string]any{"display_name": "M1", "context": 100, "reasoning_level": "high"},
			"m2": map[string]any{},
		},
	}
	if err := WriteProvider(path, "p1", first); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Providers["p1"].DisplayName != "P1" || !cfg.Providers["p1"].FullURL {
		t.Fatalf("metadata lost: %+v", cfg.Providers["p1"])
	}
	if cfg.Providers["p1"].Models["m1"].ReasoningLevel != "high" {
		t.Fatalf("model metadata lost: %+v", cfg.Providers["p1"].Models)
	}
	// Replace drops removed models (merge would keep m2).
	second := map[string]any{
		"api_type": "openai-chat", "base_url": "https://b.example/v1",
		"models": map[string]any{"m3": map[string]any{}},
	}
	if err := WriteProvider(path, "p1", second); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Providers["p1"].Models["m2"]; ok {
		t.Fatal("replace must drop m2")
	}
	if _, ok := cfg.Providers["p1"].Models["m3"]; !ok {
		t.Fatal("replace must add m3")
	}
	if cfg.Providers["p1"].DisplayName != "" {
		t.Fatal("replace must clear removed metadata")
	}
	// Unrelated sections survive; delete is idempotent.
	if err := WritePatch(path, map[string]any{
		"permissions": map[string]any{"mode": "ask"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := DeleteProvider(path, "p1"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteProvider(path, "p1"); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Providers["p1"]; ok {
		t.Fatal("p1 must be deleted")
	}
	if cfg.Permissions.Mode != "ask" {
		t.Fatalf("unrelated section lost: %+v", cfg.Permissions)
	}
	if err := DeleteProvider("", "p1"); err == nil {
		t.Fatal("empty path must fail")
	}
}

func TestWriteRecentModelsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := WritePatch(path, map[string]any{
		"recent_models": []any{
			map[string]any{"provider": "deepseek", "model": "deepseek-reasoner"},
			map[string]any{"provider": "openai", "model": "gpt-4o"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.RecentModels) != 2 {
		t.Fatalf("expected 2 recent_models, got %+v", cfg.RecentModels)
	}
	if cfg.RecentModels[0].Provider != "deepseek" || cfg.RecentModels[0].Model != "deepseek-reasoner" {
		t.Fatalf("unexpected first recent model: %+v", cfg.RecentModels[0])
	}
	if cfg.RecentModels[1].Provider != "openai" || cfg.RecentModels[1].Model != "gpt-4o" {
		t.Fatalf("unexpected second recent model: %+v", cfg.RecentModels[1])
	}
}
