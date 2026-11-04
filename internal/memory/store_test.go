package memory

import (
	"context"
	"strings"
	"testing"

	"nekomata/internal/store"
)

func newBacked(t *testing.T) (*Service, store.Store) {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p1", "P1", ".")
	return NewStoreService(st), st
}

func TestStoreBackedIsolationAndWriteModes(t *testing.T) {
	s, st := newBacked(t)
	defer st.Close()
	ctx := context.Background()
	if _, err := s.WriteContext(ctx, ScopeProject, "A", "fact", "alpha project A"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteContext(ctx, ScopeProject, "B", "fact", "beta project B"); err != nil {
		t.Fatal(err)
	}
	got, err := s.SearchContext(ctx, ScopeProject, "A", "alpha", 5)
	if err != nil || len(got) != 1 {
		t.Fatalf("search A: %+v %v", got, err)
	}
	leak, _ := s.SearchContext(ctx, ScopeProject, "B", "alpha", 5)
	if len(leak) != 0 {
		t.Fatal("cross-project leak")
	}
	// Global defaults to review (inbox).
	e, err := s.WriteContext(ctx, ScopeGlobal, "", "preference", "likes cats")
	if err != nil {
		t.Fatal(err)
	}
	if e.Status != "inbox" {
		t.Fatalf("global review mode: %s", e.Status)
	}
	// secret scan
	if _, err := s.WriteContext(ctx, ScopeProject, "A", "fact", "api_key=sk-secret"); err == nil {
		t.Fatal("secret write allowed")
	}
	// write off
	sc := s.Scopes[ScopeSession]
	sc.WriteMode = "off"
	s.Scopes[ScopeSession] = sc
	if _, err := s.WriteContext(ctx, ScopeSession, "t1", "fact", "nope"); err == nil {
		t.Fatal("write_mode=off allowed")
	}
}

func TestStoreBackedDedupMerge(t *testing.T) {
	s, st := newBacked(t)
	defer st.Close()
	ctx := context.Background()
	a, err := s.WriteContext(ctx, ScopeSession, "t1", "fact", "the build is green today")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.WriteContext(ctx, ScopeSession, "t1", "fact", "the build is green today!")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != b.ID {
		t.Fatalf("near duplicate not merged: %s %s", a.ID, b.ID)
	}
}

func TestInjectBudgetAndPinned(t *testing.T) {
	s, st := newBacked(t)
	defer st.Close()
	ctx := context.Background()
	s.InjectBudgetTokens = 20
	pinned, _ := s.WriteContext(ctx, ScopeProject, "p1", "decision", "always use tabs")
	if err := s.Update(ctx, pinned.ID, func(e *Entry) { e.Pinned = true }); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		_, _ = s.WriteContext(ctx, ScopeProject, "p1", "fact", strings.Repeat("filler ", 20))
	}
	text, ids, err := s.Inject(ctx, "p1", "t1", "tabs")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "always use tabs") {
		t.Fatalf("pinned entry missing: %q", text)
	}
	if len(ids) == 0 {
		t.Fatal("no ids")
	}
	if estimateTokens(text) > s.InjectBudgetTokens {
		t.Fatalf("budget exceeded: %d > %d", estimateTokens(text), s.InjectBudgetTokens)
	}
}

func TestSweepArchivesStoreBacked(t *testing.T) {
	s, st := newBacked(t)
	defer st.Close()
	ctx := context.Background()
	e, _ := s.WriteContext(ctx, ScopeProject, "p1", "fact", "old")
	_ = s.Update(ctx, e.ID, func(x *Entry) { x.CreatedAt = 1; x.UpdatedAt = 1; x.LastUsed = 1 })
	if n := s.SweepArchives(30); n != 1 {
		t.Fatalf("archived %d", n)
	}
	list, _ := s.List(ctx, ScopeProject, "p1", 10)
	found := false
	for _, x := range list {
		if x.ID == e.ID {
			found = true
			if x.Status != "archived" {
				t.Fatalf("status: %s", x.Status)
			}
		}
	}
	if !found {
		t.Fatal("archived entry should remain queryable")
	}
}
