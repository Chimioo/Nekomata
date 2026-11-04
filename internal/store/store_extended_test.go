package store

import (
	"context"
	"path/filepath"
	"testing"

	"nekomata/internal/domain"
)

func openExtended(t *testing.T) (Store, context.Context, string) {
	t.Helper()
	st, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := st.CreateProject(ctx, "p1", "P1", "."); err != nil {
		t.Fatal(err)
	}
	tid := string(domain.NewID())
	if err := st.CreateThread(ctx, Thread{ID: tid, ProjectID: "p1", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	return st, ctx, tid
}

func TestStoreTurnsAndElicitations(t *testing.T) {
	st, ctx, tid := openExtended(t)
	defer st.Close()
	if err := st.CreateTurn(ctx, Turn{ID: "turn1", ThreadID: tid, Status: "running"}); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetTurn(ctx, "turn1")
	if err != nil || got.Status != "running" {
		t.Fatalf("get turn: %+v %v", got, err)
	}
	if err := st.UpdateTurn(ctx, "turn1", func(x *Turn) error { x.Status = "completed"; x.Step = 3; return nil }); err != nil {
		t.Fatal(err)
	}
	turns, err := st.ListTurns(ctx, tid)
	if err != nil || len(turns) != 1 || turns[0].Step != 3 {
		t.Fatalf("list turns: %+v %v", turns, err)
	}
	if err := st.CreateElicitation(ctx, Elicitation{ID: "e1", ThreadID: tid, Prompt: "q"}); err != nil {
		t.Fatal(err)
	}
	if err := st.ResolveElicitation(ctx, "e1", map[string]any{"answer": "yes"}); err != nil {
		t.Fatal(err)
	}
	if err := st.ResolveElicitation(ctx, "e1", nil); err == nil {
		t.Fatal("double resolve must conflict")
	}
	e, err := st.GetElicitation(ctx, "e1")
	if err != nil || e.Status != "answered" {
		t.Fatalf("elicitation: %+v %v", e, err)
	}
}

func TestStoreDevicesTrustUsageApprovals(t *testing.T) {
	st, ctx, tid := openExtended(t)
	defer st.Close()
	if err := st.UpsertDevice(ctx, Device{ID: "d1", Name: "phone", Pubkey: []byte("key"), Scopes: []string{"chat"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.RevokeDevice(ctx, "d1"); err != nil {
		t.Fatal(err)
	}
	d, err := st.GetDevice(ctx, "d1")
	if err != nil || !d.Revoked {
		t.Fatalf("device: %+v %v", d, err)
	}
	ds, _ := st.ListDevices(ctx)
	if len(ds) != 1 {
		t.Fatal("list devices")
	}
	if err := st.SetTrust(ctx, TrustRec{ProjectID: "p1", Fingerprint: "fp", DecidedBy: "dev"}); err != nil {
		t.Fatal(err)
	}
	tr, err := st.GetTrust(ctx, "p1")
	if err != nil || tr.Fingerprint != "fp" {
		t.Fatalf("trust: %+v %v", tr, err)
	}
	if err := st.AddUsage(ctx, UsageRow{ThreadID: tid, Provider: "p", Model: "m", InTok: 3}); err != nil {
		t.Fatal(err)
	}
	us, err := st.ListUsage(ctx, tid, 10)
	if err != nil || len(us) != 1 || us[0].InTok != 3 {
		t.Fatalf("usage: %+v %v", us, err)
	}
	if err := st.CreateApproval(ctx, "a1", tid, "edit", "tool", map[string]any{"x": 1}); err != nil {
		t.Fatal(err)
	}
	a, err := st.GetApproval(ctx, "a1")
	if err != nil || a.Status != "pending" || a.Request["x"] == nil {
		t.Fatalf("approval: %+v %v", a, err)
	}
	if _, err := st.CASApproval(ctx, "a1", "pending", "approved", map[string]any{"ok": true}); err != nil {
		t.Fatal(err)
	}
	as, err := st.ListApprovals(ctx, tid, "approved", 10)
	if err != nil || len(as) != 1 {
		t.Fatalf("list approvals: %+v %v", as, err)
	}
}

func TestStoreMemoriesIsolationAndSearch(t *testing.T) {
	st, ctx, tid := openExtended(t)
	defer st.Close()
	pa, pb := "projA", "projB"
	if _, err := st.PutMemory(ctx, MemoryEntry{Scope: "project", ScopeID: &pa, Kind: "fact", Content: "alpha secret"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutMemory(ctx, MemoryEntry{Scope: "project", ScopeID: &pb, Kind: "fact", Content: "beta other"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutMemory(ctx, MemoryEntry{Scope: "session", ScopeID: &tid, Kind: "todo", Content: "session alpha"}); err != nil {
		t.Fatal(err)
	}
	got, err := st.ListMemories(ctx, "project", pa, 10)
	if err != nil || len(got) != 1 || got[0].Content != "alpha secret" {
		t.Fatalf("isolation: %+v %v", got, err)
	}
	hits, err := st.SearchMemories(ctx, "project", pa, "alpha", 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("memory search: %+v %v", hits, err)
	}
	other, _ := st.SearchMemories(ctx, "project", pb, "alpha", 10)
	if len(other) != 0 {
		t.Fatal("scope isolation leaked in search")
	}
	if err := st.UpdateMemory(ctx, got[0].ID, func(m *MemoryEntry) error { m.Pinned = true; m.Content = "alpha pinned"; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteMemory(ctx, got[0].ID); err != nil {
		t.Fatal(err)
	}
	after, _ := st.ListMemories(ctx, "project", pa, 10)
	if len(after) != 0 {
		t.Fatal("delete failed")
	}
	bad := "x"
	if _, err := st.PutMemory(ctx, MemoryEntry{Scope: "global", ScopeID: &bad, Kind: "fact", Content: "y"}); err == nil {
		t.Fatal("global with scope id must fail")
	}
}

func TestStoreSearchProjectFilter(t *testing.T) {
	st, ctx, tid := openExtended(t)
	defer st.Close()
	_, err := st.AppendItem(ctx, Item{ThreadID: tid, Kind: domain.KindUserMessage, Origin: domain.OriginUser, ModelRole: domain.RoleUser, Vis: 15, Status: "completed", Payload: map[string]any{"text": "hello nekomata"}})
	if err != nil {
		t.Fatal(err)
	}
	p := "p1"
	hits, err := st.SearchItems(ctx, "nekomata", &p, 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("search: %+v %v", hits, err)
	}
	p2 := "other"
	hits2, err := st.SearchItems(ctx, "nekomata", &p2, 10)
	if err != nil || len(hits2) != 0 {
		t.Fatalf("project filter: %+v %v", hits2, err)
	}
}

func TestStoreFilePersistsAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nekomata.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := st.CreateProject(ctx, "p", "P", "."); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateThread(ctx, Thread{ID: "t1", ProjectID: "p", Title: "x", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendItem(ctx, Item{ThreadID: "t1", Kind: domain.KindUserMessage, Origin: domain.OriginUser, ModelRole: domain.RoleUser, Vis: 15, Status: "completed", Payload: map[string]any{"text": "persisted"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	items, err := st2.ListItems(ctx, "t1", 0, 10)
	if err != nil || len(items) != 1 || items[0].Payload["text"] != "persisted" {
		t.Fatalf("reopen: %+v %v", items, err)
	}
}
