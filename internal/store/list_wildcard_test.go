package store

import (
	"context"
	"testing"
)

// ListMemories("", "", …) must enumerate every non-superseded memory on both
// backends (sqlite treats empty scope as no filter; the in-memory backend now
// matches). The offline memory tidy depends on this enumeration.
func TestListMemoriesWildcardParity(t *testing.T) {
	for _, open := range []struct {
		name string
		fn   func() (Store, error)
	}{
		{"memory", OpenMemory},
		{"sqlite", func() (Store, error) { return Open(t.TempDir() + "/t.db") }},
	} {
		st, err := open.fn()
		if err != nil {
			t.Fatalf("%s: %v", open.name, err)
		}
		ctx := context.Background()
		pa, pb := "pa", "pb"
		if _, err := st.PutMemory(ctx, MemoryEntry{Scope: "project", ScopeID: &pa, Kind: "fact", Content: "alpha", Status: "active"}); err != nil {
			t.Fatalf("%s: %v", open.name, err)
		}
		if _, err := st.PutMemory(ctx, MemoryEntry{Scope: "project", ScopeID: &pb, Kind: "fact", Content: "beta", Status: "active"}); err != nil {
			t.Fatalf("%s: %v", open.name, err)
		}
		if _, err := st.PutMemory(ctx, MemoryEntry{Scope: "global", Kind: "fact", Content: "gamma", Status: "active"}); err != nil {
			t.Fatalf("%s: %v", open.name, err)
		}
		all, err := st.ListMemories(ctx, "", "", 100)
		if err != nil || len(all) != 3 {
			t.Fatalf("%s: wildcard must return all 3, got %d %v", open.name, len(all), err)
		}
		proj, err := st.ListMemories(ctx, "project", "", 100)
		if err != nil || len(proj) != 2 {
			t.Fatalf("%s: project wildcard scope_id must return 2, got %d %v", open.name, len(proj), err)
		}
		one, err := st.ListMemories(ctx, "project", "pa", 100)
		if err != nil || len(one) != 1 {
			t.Fatalf("%s: concrete scope_id must return 1, got %d %v", open.name, len(one), err)
		}
		_ = st.Close()
	}
}
