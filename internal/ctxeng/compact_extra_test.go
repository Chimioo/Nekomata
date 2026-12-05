package ctxeng

import (
	"context"
	"strings"
	"testing"

	"nekomata/internal/domain"
	"nekomata/internal/store"
)

func TestL2RetryThenSuccess(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	seedThread(t, st, tid, 5)
	e := New(st)
	eng := e.(*engine)
	calls := 0
	eng.SetCompactOptions(CompactOptions{
		Summarizer: func(ctx context.Context, in string) (string, []string, error) {
			calls++
			if calls == 1 {
				return "", nil, context.DeadlineExceeded
			}
			return "recovered", []string{"n1"}, nil
		},
	})
	it, err := e.CompactNow(tid, "")
	if err != nil {
		t.Fatal(err)
	}
	if it.Payload["variant"] != "full" {
		t.Fatalf("retry should recover to full, got %v", it.Payload["variant"])
	}
	if calls != 2 {
		t.Fatalf("expected exactly 1 retry (2 calls), got %d", calls)
	}
}

func TestL2FailureKeepsRangeVisibleThenGivesUp(t *testing.T) {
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
	visible := func() int {
		items, _ := st.ListItems(ctx, tid, 0, 200)
		n := 0
		for _, it := range items {
			if it.SupersededBy == nil && domain.VisibleForModel(it) {
				n++
			}
		}
		return n
	}
	before := visible()
	first, err := e.CompactNow(tid, "")
	if err != nil {
		t.Fatal(err)
	}
	if first.Payload["variant"] != "l1only" {
		t.Fatalf("expected l1only, got %v", first.Payload["variant"])
	}
	if first.Payload["reason"] != "llm_failed_retry_pending" {
		t.Fatalf("first failure must stay retry-pending, got %v", first.Payload["reason"])
	}
	if got := visible(); got != before+1 {
		t.Fatalf("first failure must not cover the range (visible %d -> %d)", before, got)
	}
	second, err := e.CompactNow(tid, "")
	if err != nil {
		t.Fatal(err)
	}
	if second.Payload["reason"] != "llm_failed" {
		t.Fatalf("consecutive failures must give up and cover, got %v", second.Payload["reason"])
	}
	items, _ := st.ListItems(ctx, tid, 0, 200)
	covered := 0
	for _, it := range items {
		if it.SupersededBy != nil {
			covered++
		}
	}
	if covered == 0 {
		t.Fatal("give-up compaction must supersede the range")
	}
}

func TestSessionNotesRendered(t *testing.T) {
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
			return "the summary", []string{"operator-note-xyz"}, nil
		},
	})
	if _, err := e.CompactNow(tid, ""); err != nil {
		t.Fatal(err)
	}
	items, _ := st.ListItems(ctx, tid, 0, 200)
	req, err := e.BuildRequest(tid, items, BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var joined string
	for _, m := range req.Messages {
		joined += m.Text + "\n"
	}
	if !strings.Contains(joined, "the summary") {
		t.Fatalf("summary missing from request: %q", joined)
	}
	if !strings.Contains(joined, "operator-note-xyz") {
		t.Fatalf("session_notes must ride with the summary: %q", joined)
	}
}

func TestNoDuplicateCompactionAfterCover(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	seedThread(t, st, tid, 6)
	e := New(st)
	eng := e.(*engine)
	eng.SetCompactOptions(CompactOptions{
		WindowTokens: 10, // force the trigger
		Summarizer: func(ctx context.Context, in string) (string, []string, error) {
			return "sum", nil, nil
		},
	})
	did, err := e.MaybeCompactWithWindow(tid, 0, 10)
	if err != nil || !did {
		t.Fatalf("first compact should fire: %v %v", did, err)
	}
	count := func() int {
		items, _ := st.ListItems(ctx, tid, 0, 200)
		n := 0
		for _, it := range items {
			if it.Kind == domain.KindCompaction && it.SupersededBy == nil {
				n++
			}
		}
		return n
	}
	if count() != 1 {
		t.Fatalf("expected exactly 1 compaction item, got %d", count())
	}
	// Covered history is invisible now: with a sane window nothing re-fires.
	did2, err := e.MaybeCompactWithWindow(tid, 0, 128000)
	if err != nil || did2 {
		t.Fatalf("covered range must not re-trigger: %v %v", did2, err)
	}
	if count() != 1 {
		t.Fatalf("no duplicate compaction item allowed, got %d", count())
	}
}

func TestReasoningTrimKeepsTwo(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	turnA := "turn-A"
	turnB := "turn-B"
	_ = st.CreateTurn(ctx, store.Turn{ID: turnA, ThreadID: tid, Status: "completed", StartedAt: 1})
	_ = st.CreateTurn(ctx, store.Turn{ID: turnB, ThreadID: tid, Status: "completed", StartedAt: 2})
	for i := 0; i < 4; i++ {
		_, _ = st.AppendItem(ctx, store.Item{
			ThreadID: tid, TurnID: &turnA,
			Kind: domain.KindReasoning, Origin: domain.OriginModel,
			ModelRole: domain.RoleAssistant, Vis: 3, Status: "completed",
			Payload: map[string]any{"text": "reasoning body", "provider": "fake"},
		})
	}
	_, _ = st.AppendItem(ctx, store.Item{
		ThreadID: tid, TurnID: &turnB,
		Kind: domain.KindUserMessage, Origin: domain.OriginUser,
		ModelRole: domain.RoleUser, Vis: 15, Status: "completed",
		Payload: map[string]any{"text": "keep me"},
	})
	e := New(st)
	eng := e.(*engine)
	eng.SetCompactOptions(CompactOptions{
		Summarizer: func(ctx context.Context, in string) (string, []string, error) {
			return "", nil, context.DeadlineExceeded // keep range visible
		},
	})
	if _, err := e.CompactNow(tid, ""); err != nil {
		t.Fatal(err)
	}
	items, _ := st.ListItems(ctx, tid, 0, 200)
	visReason, stubs := 0, 0
	for _, it := range items {
		if it.SupersededBy != nil {
			continue
		}
		if it.Kind == domain.KindReasoning {
			visReason++
		}
		if it.Kind == domain.KindCompaction {
			if r, _ := it.Payload["reason"].(string); r == "l1_reasoning_trim" {
				stubs++
			}
		}
	}
	if visReason != 2 || stubs != 2 {
		t.Fatalf("must keep newest 2 reasoning + 2 trim stubs, got visible=%d stubs=%d", visReason, stubs)
	}
}

func TestRevertAppendsNotice(t *testing.T) {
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
			return "sum", nil, nil
		},
	})
	it, err := e.CompactNow(tid, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Revert(it.ID); err != nil {
		t.Fatal(err)
	}
	items, _ := st.ListItems(ctx, tid, 0, 200)
	found := false
	for _, it := range items {
		if it.Kind == domain.KindNotice {
			if tx, _ := it.Payload["text"].(string); strings.Contains(tx, "reverted") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("revert must append a notice")
	}
}

func TestCalibrationUsesMax(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	seedThread(t, st, tid, 4)
	e := New(st)
	// lastUsage dwarfs the real estimate but the window is astronomic:
	// no trigger, calibration records estimate - lastUsage (negative).
	did, err := e.MaybeCompactWithWindow(tid, 50000, 1<<30)
	if err != nil || did {
		t.Fatalf("must not fire: %v %v", did, err)
	}
	if got := e.Calibration(tid); got >= 0 {
		t.Fatalf("calibration should be negative when usage dominates, got %d", got)
	}
	if _, _, ok := e.LastCompaction(tid); ok {
		t.Fatal("no compaction should be recorded")
	}
}
