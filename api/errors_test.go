package api

import "testing"

func TestMapKindExhaustive(t *testing.T) {
	kinds := []string{"auth", "scope", "not_found", "conflict", "rate_limited", "provider", "context_overflow", "overloaded", "network", "content_filter", "invalid_config", "cancelled", "internal"}
	seen := map[int]bool{}
	for _, k := range kinds {
		m := MapKind(k, true)
		if m.Code == 0 || m.DataKind == "" {
			t.Fatalf("bad mapping for %s", k)
		}
		seen[m.Code] = true
	}
	// cancelled must be -32000 non-retryable (unique exception)
	m := MapKind("cancelled", true)
	if m.Code != CodeInternal || m.Retryable {
		t.Fatal("cancelled mapping wrong")
	}
	// unknown falls back to internal
	u := MapKind("nope", false)
	if u.Code != CodeInternal {
		t.Fatal("fallback wrong")
	}
}
