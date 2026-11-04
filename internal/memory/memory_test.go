package memory

import (
	"context"
	"testing"
)

func TestIsolation(t *testing.T) {
	s := NewService()
	if _, err := s.Write(ScopeProject, "A", "fact", "alpha fact here"); err != nil {
		t.Fatal(err)
	}
	got := s.Search(ScopeProject, "B", "alpha", 5)
	if len(got) != 0 {
		t.Fatal("A must not leak into B")
	}
	got = s.Search(ScopeProject, "A", "alpha", 5)
	if len(got) != 1 {
		t.Fatalf("expected 1, got %d", len(got))
	}
}

func TestDedupMerge(t *testing.T) {
	s := NewService()
	a, _ := s.Write(ScopeSession, "t1", "fact", "the build is green today")
	b, err := s.Write(ScopeSession, "t1", "fact", "the build is green today!")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != b.ID {
		t.Fatal("near-dup should merge")
	}
}

func TestSecretDenied(t *testing.T) {
	s := NewService()
	if _, err := s.Write(ScopeSession, "t1", "fact", "api_key=sk-1234"); err == nil {
		t.Fatal("secret must be denied")
	}
}

func TestReviewMode(t *testing.T) {
	s := NewService()
	e, err := s.Write(ScopeGlobal, "", "preference", "likes cats")
	if err != nil {
		t.Fatal(err)
	}
	if e.Status != "inbox" {
		t.Fatalf("global default review, got %s", e.Status)
	}
}

func TestArchiveSweep(t *testing.T) {
	s := NewService()
	e, _ := s.Write(ScopeSession, "t1", "fact", "old fact xyz")
	_ = s.Update(context.Background(), e.ID, func(x *Entry) {
		x.LastUsed = 1
		x.CreatedAt = 1
	})
	if n := s.SweepArchives(30); n != 1 {
		t.Fatalf("expected 1 archived, got %d", n)
	}
	if got := s.Search(ScopeSession, "t1", "old fact", 5); len(got) != 0 {
		t.Fatal("archived must not inject")
	}
}
