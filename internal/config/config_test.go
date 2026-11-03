package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultsValid(t *testing.T) {
	if err := Validate(Defaults()); err != nil {
		t.Fatal(err)
	}
}

func TestLoadAndMerge(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	content := "[permissions]\nmode = \"readonly\"\n[sandbox]\nmode = \"read-only\"\n[memory]\nenabled = true\ntop_k = 3\n"
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Permissions.Mode != "readonly" {
		t.Fatalf("mode=%s", cfg.Permissions.Mode)
	}
	base := Defaults()
	merged := Merge(base, cfg)
	if merged.Permissions.Mode != "readonly" {
		t.Fatal("merge failed")
	}
}

func TestInvalidTopK(t *testing.T) {
	c := Defaults()
	c.Memory.TopK = 99
	if err := Validate(c); err == nil {
		t.Fatal("expected top_k error")
	}
}

func TestTrustFingerprintStable(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "config.toml"), []byte("x=1"), 0644)
	a, _ := TrustFingerprint(dir)
	b, _ := TrustFingerprint(dir)
	if a != b || a == "" {
		t.Fatal("fingerprint unstable")
	}
}
