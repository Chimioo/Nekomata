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
