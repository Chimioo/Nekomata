package memory

import (
	"context"
	"sync"
	"testing"
)

// TestSetEnabledLive: the master switch gates writes, reads, listing and
// injection without a restart (settings toggle via config hot-reload).
func TestSetEnabledLive(t *testing.T) {
	s := NewService()
	ctx := context.Background()
	if _, err := s.WriteContext(ctx, ScopeSession, "s1", "fact", "the sky is blue"); err != nil {
		t.Fatalf("write while enabled: %v", err)
	}
	s.SetEnabled(false)
	if _, err := s.WriteContext(ctx, ScopeSession, "s1", "fact", "x"); err == nil {
		t.Fatal("write while disabled must fail")
	}
	if out, _ := s.SearchContext(ctx, ScopeSession, "s1", "sky", 5); len(out) != 0 {
		t.Fatalf("search while disabled must be empty: %+v", out)
	}
	if out, _ := s.List(ctx, ScopeSession, "s1", 10); len(out) != 0 {
		t.Fatalf("list while disabled must be empty: %+v", out)
	}
	if text, _, _ := s.Inject(ctx, "p", "t", "sky"); text != "" {
		t.Fatalf("inject while disabled must be empty: %q", text)
	}
	s.SetEnabled(true)
	if out, _ := s.SearchContext(ctx, ScopeSession, "s1", "sky", 5); len(out) == 0 {
		t.Fatal("search after re-enable must find the fact")
	}
}

// TestSetEnabledRace: concurrent flips and reads must stay race-clean
// (the watcher goroutine writes while turns read).
func TestSetEnabledRace(t *testing.T) {
	s := NewService()
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				s.SetEnabled(j%2 == 0)
				_, _ = s.SearchContext(context.Background(), ScopeSession, "s", "q", 5)
				_, _, _ = s.Inject(context.Background(), "p", "t", "q")
			}
		}(i)
	}
	wg.Wait()
}
