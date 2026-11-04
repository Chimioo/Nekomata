package memory

import (
	"context"
	"testing"

	"nekomata/internal/store"
)

func TestTidyDisabledByDefault(t *testing.T) {
	s := NewService()
	if _, err := s.Tidy(context.Background()); err == nil {
		t.Fatal("tidy must require opt-in")
	}
	st, _ := store.OpenMemory()
	defer st.Close()
	sb := NewStoreService(st)
	if _, err := sb.Tidy(context.Background()); err == nil {
		t.Fatal("store-backed tidy must require opt-in")
	}
}

func TestTidyMergesBatchDupsInMemory(t *testing.T) {
	s := NewService()
	s.TidyEnabled = true
	ctx := context.Background()
	// Bypass write-time dedup by inserting directly (simulates pre-existing
	// rows accumulated before dedup or via import).
	mk := func(id, content string, created int64) {
		t.Helper()
		s.mu.Lock()
		defer s.mu.Unlock()
		s.entries[id] = &Entry{
			ID: id, Scope: ScopeProject, ScopeID: "p1", Kind: "fact",
			Content: content, Status: "active", UseCount: 1,
			CreatedAt: created, UpdatedAt: created,
		}
	}
	mk("e1", "the deploy checklist is green today", 100)
	mk("e2", "the deploy checklist is green today!", 200)
	mk("e3", "completely unrelated dinner plan", 300)
	rep, err := s.Tidy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Merged != 1 {
		t.Fatalf("expected 1 merge, got %+v", rep)
	}
	if rep.Scanned != 3 {
		t.Fatalf("scanned must equal pre-run live total 3, got %+v", rep)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries["e2"].Status != "superseded" || s.entries["e2"].Supersedes != "e1" {
		t.Fatalf("loser must be superseded by winner: %+v", s.entries["e2"])
	}
	if s.entries["e1"].UseCount != 2 {
		t.Fatalf("winner use count must sum, got %d", s.entries["e1"].UseCount)
	}
}

func TestTidyPinnedExemptAndArchival(t *testing.T) {
	s := NewService()
	s.TidyEnabled = true
	s.ArchivedAfterDays = 30
	ctx := context.Background()
	old, _ := s.Write(ScopeSession, "t1", "fact", "old unpinned fact about deploy pipeline")
	_ = s.Update(ctx, old.ID, func(x *Entry) {
		x.LastUsed = 1
		x.CreatedAt = 1
	})
	pinned, _ := s.Write(ScopeSession, "t1", "fact", "old pinned fact about dinner recipes")
	_ = s.Update(ctx, pinned.ID, func(x *Entry) {
		x.Pinned = true
		x.LastUsed = 1
		x.CreatedAt = 1
	})
	rep, err := s.Tidy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Archived != 1 {
		t.Fatalf("expected 1 archival (pinned exempt), got %+v", rep)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries[pinned.ID].Status == "archived" {
		t.Fatal("pinned must be exempt from decay")
	}
}

func TestTidyStoreBackedMergeAndIsolation(t *testing.T) {
	st, _ := store.OpenMemory()
	defer st.Close()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p1", "P1", ".")
	s := NewStoreService(st)
	s.TidyEnabled = true
	// Insert near-dups directly through the store to bypass write-time dedup.
	put := func(scopeID, content string, created int64) string {
		t.Helper()
		sid := scopeID
		m, err := st.PutMemory(ctx, store.MemoryEntry{
			Scope: "project", ScopeID: &sid, Kind: "fact",
			Content: content, Status: "active",
			CreatedAt: created, UpdatedAt: created,
		})
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	idA := put("p1", "the deploy checklist is green today", 100)
	idB := put("p1", "the deploy checklist is green today!", 200)
	idC := put("other", "the deploy checklist is green today!", 150)
	rep, err := s.Tidy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Merged != 1 {
		t.Fatalf("must merge only within the same scope_id, got %+v", rep)
	}
	list, _ := st.ListMemories(ctx, "project", "p1", 10)
	live := 0
	for _, m := range list {
		if m.Status == "active" || m.Status == "inbox" {
			live++
			if m.ID != idA {
				t.Fatalf("winner must be earliest %s, got %s", idA, m.ID)
			}
		}
		if m.ID == idB && m.Status != "superseded" {
			t.Fatalf("loser %s must be superseded", idB)
		}
	}
	if live != 1 {
		t.Fatalf("p1 must retain exactly the winner live, got %d", live)
	}
	other, _ := st.ListMemories(ctx, "project", "other", 10)
	if len(other) != 1 || other[0].ID != idC {
		t.Fatalf("other scope must be untouched: %+v", other)
	}
}
