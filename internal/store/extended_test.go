//go:build nosqlite

package store

import "context"
import "testing"

func TestExtendedTables(t *testing.T) {
	st, _ := OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p1", "P1", ".")
	th := Thread{ID: "th1", ProjectID: "p1", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1}
	if err := st.CreateThread(ctx, th); err != nil {
		t.Fatal(err)
	}
	ms := st.(*memoryStore)
	if err := ms.CreateTurn(ctx, Turn{ID: "turn1", ThreadID: "th1", Status: "completed"}); err != nil {
		t.Fatal(err)
	}
	turns, _ := ms.ListTurns(ctx, "th1")
	if len(turns) != 1 {
		t.Fatal("turns")
	}
	if err := ms.CreateElicitation(ctx, Elicitation{ID: "e1", ThreadID: "th1", Prompt: "q"}); err != nil {
		t.Fatal(err)
	}
	if err := ms.ResolveElicitation(ctx, "e1", map[string]any{"a": 1}); err != nil {
		t.Fatal(err)
	}
	if err := ms.ResolveElicitation(ctx, "e1", nil); err == nil {
		t.Fatal("double resolve should fail")
	}
	if err := ms.UpsertDevice(ctx, Device{ID: "d1", Name: "phone"}); err != nil {
		t.Fatal(err)
	}
	if err := ms.RevokeDevice(ctx, "d1"); err != nil {
		t.Fatal(err)
	}
	d, _ := ms.GetDevice(ctx, "d1")
	if !d.Revoked {
		t.Fatal("revoked")
	}
	sidA := "projA"
	if _, err := ms.PutMemory(ctx, MemoryEntry{Scope: "project", ScopeID: &sidA, Kind: "fact", Content: "secret A"}); err != nil {
		t.Fatal(err)
	}
	got, _ := ms.ListMemories(ctx, "project", "projB", 10)
	for _, m := range got {
		if m.ScopeID != nil && *m.ScopeID == "projA" {
			t.Fatal("isolation leak")
		}
	}
	bad := "x"
	if _, err := ms.PutMemory(ctx, MemoryEntry{Scope: "global", ScopeID: &bad, Kind: "fact", Content: "y"}); err == nil {
		t.Fatal("global with scope id should fail")
	}
	if err := ms.SetTrust(ctx, TrustRec{ProjectID: "p1", Fingerprint: "fp1"}); err != nil {
		t.Fatal(err)
	}
	tr, _ := ms.GetTrust(ctx, "p1")
	if tr.Fingerprint != "fp1" {
		t.Fatal("trust")
	}
	_ = st.AddUsage(ctx, UsageRow{ThreadID: "th1", Provider: "openai", Model: "m"})
	us, _ := ms.ListUsage(ctx, "th1", 10)
	if len(us) != 1 {
		t.Fatal("usage")
	}
}
