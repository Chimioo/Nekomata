package ctxeng

import (
	"context"
	"strings"
	"testing"

	"nekomata/internal/domain"
	"nekomata/internal/store"
)

func seedThread(t *testing.T, st store.Store, tid string, n int) {
	t.Helper()
	ctx := context.Background()
	turnA := "turn-A"
	turnB := "turn-B"
	if err := st.CreateTurn(ctx, store.Turn{ID: turnA, ThreadID: tid, Status: "completed", StartedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateTurn(ctx, store.Turn{ID: turnB, ThreadID: tid, Status: "completed", StartedAt: 2}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		turn := turnA
		if i >= n-2 {
			turn = turnB
		}
		_, err := st.AppendItem(ctx, store.Item{
			ThreadID: tid, TurnID: &turn,
			Kind: domain.KindUserMessage, Origin: domain.OriginUser,
			ModelRole: domain.RoleUser, Vis: 15, Status: "completed",
			Payload: map[string]any{"text": "msg number " + strings.Repeat("x", 10)},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestMaybeCompactBelowThreshold(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	seedThread(t, st, tid, 4)
	e := New(st)
	did, err := e.MaybeCompact(tid, 10)
	if err != nil || did {
		t.Fatalf("should not compact: did=%v err=%v", did, err)
	}
}

func TestCompactNowL2AndRevert(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	seedThread(t, st, tid, 6)
	e := New(st)
	eng := e.(*engine)
	eng.SetCompactOptions(CompactOptions{
		Summarizer: func(ctx context.Context, in string) (string, []string, error) {
			return "summary of thread", []string{"n1"}, nil
		},
	})
	it, err := e.CompactNow(tid, "")
	if err != nil {
		t.Fatal(err)
	}
	if it.Payload["variant"] != "full" {
		t.Fatalf("expected full variant, got %v", it.Payload["variant"])
	}
	items, _ := st.ListItems(ctx, tid, 0, 100)
	covered := 0
	for _, x := range items {
		if x.SupersededBy != nil {
			covered++
		}
	}
	if covered == 0 {
		t.Fatal("expected superseded items")
	}
	// Revert restores visibility.
	if err := e.Revert(it.ID); err != nil {
		t.Fatal(err)
	}
	items2, _ := st.ListItems(ctx, tid, 0, 100)
	for _, x := range items2 {
		if x.SupersededBy != nil {
			t.Fatal("revert should clear superseded_by")
		}
	}
}

func TestCompactL1FallbackOnLLMFailure(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	seedThread(t, st, tid, 5)
	e := New(st)
	eng := e.(*engine)
	eng.SetCompactOptions(CompactOptions{
		Summarizer: func(ctx context.Context, in string) (string, []string, error) {
			return "", nil, context.DeadlineExceeded
		},
	})
	it, err := e.CompactNow(tid, "")
	if err != nil {
		t.Fatal(err)
	}
	if it.Payload["variant"] != "l1only" {
		t.Fatalf("expected l1only fallback, got %v", it.Payload["variant"])
	}
}

func TestCompactWithCandidatesSinkAndSkillsUsed(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	turnA := "turn-A"
	turnB := "turn-B"
	if err := st.CreateTurn(ctx, store.Turn{ID: turnA, ThreadID: tid, Status: "completed", StartedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateTurn(ctx, store.Turn{ID: turnB, ThreadID: tid, Status: "completed", StartedAt: 2}); err != nil {
		t.Fatal(err)
	}
	mkUser := func(turn, text string) {
		t.Helper()
		if _, err := st.AppendItem(ctx, store.Item{
			ThreadID: tid, TurnID: &turn,
			Kind: domain.KindUserMessage, Origin: domain.OriginUser,
			ModelRole: domain.RoleUser, Vis: 15, Status: "completed",
			Payload: map[string]any{"text": text},
		}); err != nil {
			t.Fatal(err)
		}
	}
	mkUser(turnA, "msg a1")
	mkUser(turnA, "msg a2")
	if _, err := st.AppendItem(ctx, store.Item{
		ThreadID: tid, TurnID: &turnA,
		Kind: domain.KindSkillUsed, Origin: domain.OriginSkill,
		ModelRole: domain.RoleNone, Vis: int(domain.VisUI), Status: "completed",
		Payload: map[string]any{"skill": "pdf-fill", "path": "/skills/pdf-fill/SKILL.md"},
	}); err != nil {
		t.Fatal(err)
	}
	mkUser(turnA, "msg a3")
	mkUser(turnB, "msg b1")
	mkUser(turnB, "msg b2")

	e := New(st)
	eng := e.(*engine)
	var sunk []MemoryCandidate
	var sunkThread string
	eng.SetCompactOptions(CompactOptions{
		SummarizerWithCandidates: func(ctx context.Context, in string) (string, []string, []MemoryCandidate, []string, error) {
			return "sum", []string{"n1"},
				[]MemoryCandidate{
					{Scope: "session", Kind: "fact", Content: "c1"},
					{Scope: "project", Kind: "fact", Content: "c2"},
				}, []string{"llm-skill"}, nil
		},
		CandidateSink: func(threadID string, cands []MemoryCandidate) {
			sunkThread = threadID
			sunk = append([]MemoryCandidate(nil), cands...)
		},
	})
	it, err := e.CompactNow(tid, "")
	if err != nil {
		t.Fatal(err)
	}
	if it.Payload["variant"] != "full" {
		t.Fatalf("expected full, got %v", it.Payload["variant"])
	}
	if sunkThread != tid || len(sunk) != 2 {
		t.Fatalf("sink not called with 2 candidates: thread=%q n=%d", sunkThread, len(sunk))
	}
	if got, _ := it.Payload["memory_candidate_count"].(int); got != 2 {
		// JSON round-trips may decode as int; direct map holds int here.
		t.Fatalf("expected memory_candidate_count=2, got %v", it.Payload["memory_candidate_count"])
	}
	skills, _ := it.Payload["skills_used"].([]string)
	if len(skills) != 2 || skills[0] != "pdf-fill" || skills[1] != "llm-skill" {
		t.Fatalf("expected merged skills_used [pdf-fill llm-skill], got %v", it.Payload["skills_used"])
	}
}

func TestCompactWithCandidatesErrorFallsBack(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	seedThread(t, st, tid, 5)
	e := New(st)
	eng := e.(*engine)
	called := false
	eng.SetCompactOptions(CompactOptions{
		SummarizerWithCandidates: func(ctx context.Context, in string) (string, []string, []MemoryCandidate, []string, error) {
			return "", nil, nil, nil, context.DeadlineExceeded
		},
		CandidateSink: func(threadID string, cands []MemoryCandidate) { called = true },
	})
	it, err := e.CompactNow(tid, "")
	if err != nil {
		t.Fatal(err)
	}
	if it.Payload["variant"] != "l1only" {
		t.Fatalf("expected l1only on summarizer error, got %v", it.Payload["variant"])
	}
	if called {
		t.Fatal("sink must not run when L2 fails")
	}
}

func TestCompactPrefersCandidatesOverPlainSummarizer(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	seedThread(t, st, tid, 5)
	e := New(st)
	eng := e.(*engine)
	eng.SetCompactOptions(CompactOptions{
		Summarizer: func(ctx context.Context, in string) (string, []string, error) {
			return "plain", nil, nil
		},
		SummarizerWithCandidates: func(ctx context.Context, in string) (string, []string, []MemoryCandidate, []string, error) {
			return "with-cands", nil, nil, nil, nil
		},
	})
	it, err := e.CompactNow(tid, "")
	if err != nil {
		t.Fatal(err)
	}
	if it.Payload["summary"] != "with-cands" {
		t.Fatalf("expected WithCandidates precedence, got %v", it.Payload["summary"])
	}
}
