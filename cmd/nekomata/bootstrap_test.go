package main

import (
	"os"
	"testing"
)

func TestResolveBootstrapToken(t *testing.T) {
	t.Setenv("NEKOMATA_BOOTSTRAP_TOKEN", "  env-token ")
	if got := resolveBootstrapToken(""); got != "env-token" {
		t.Fatalf("env fallback must trim, got %q", got)
	}
	if got := resolveBootstrapToken(" flag-token "); got != "flag-token" {
		t.Fatalf("flag must win trimmed, got %q", got)
	}
	t.Setenv("NEKOMATA_BOOTSTRAP_TOKEN", "")
	if got := resolveBootstrapToken(""); got != "" {
		t.Fatalf("empty must disable, got %q", got)
	}
	if got := resolveBootstrapToken("   "); got != "" {
		t.Fatalf("blank flag must disable, got %q", got)
	}
	_ = os.Unsetenv("NEKOMATA_BOOTSTRAP_TOKEN")
	if got := resolveBootstrapToken(""); got != "" {
		t.Fatalf("unset env must disable, got %q", got)
	}
}
