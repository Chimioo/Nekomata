package store

import (
	"context"
	"sync"
	"testing"

	"nekomata/internal/domain"
)

func setup(t *testing.T) (Store, context.Context) {
	t.Helper()
	st, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := st.CreateProject(ctx, "p1", "P1", "."); err != nil {
		t.Fatal(err)
	}
	th := Thread{ID: string(domain.NewID()), ProjectID: "p1", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1}
	if err := st.CreateThread(ctx, th); err != nil {
		t.Fatal(err)
	}
	return st, ctx
}

func threadID(t *testing.T, st Store, ctx context.Context) string {
	ths, _, err := st.ListThreads(ctx, "p1", 10, "")
	if err != nil || len(ths) == 0 {
		t.Fatal("no threads")
	}
	return ths[0].ID
}

func TestSeqNoGaps(t *testing.T) {
	st, ctx := setup(t)
	tid := threadID(t, st, ctx)
	for i := 0; i < 5; i++ {
		_, err := st.AppendItem(ctx, Item{ThreadID: tid, Kind: domain.KindUserMessage, Origin: domain.OriginUser, ModelRole: domain.RoleUser, Vis: 15, Status: "completed", Payload: map[string]any{"text": "hi"}})
		if err != nil {
			t.Fatal(err)
		}
	}
	items, _ := st.ListItems(ctx, tid, 0, 100)
	for i, it := range items {
		if it.Seq != int64(i+1) {
			t.Fatalf("gap at %d: seq=%d", i, it.Seq)
		}
	}
}

func TestConcurrentAppend(t *testing.T) {
	st, ctx := setup(t)
	tid := threadID(t, st, ctx)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = st.AppendItem(ctx, Item{ThreadID: tid, Kind: domain.KindUserMessage, Origin: domain.OriginUser, ModelRole: domain.RoleUser, Vis: 15, Status: "completed", Payload: map[string]any{"text": "x"}})
		}()
	}
	wg.Wait()
	items, _ := st.ListItems(ctx, tid, 0, 100)
	if len(items) != 8 {
		t.Fatalf("expected 8, got %d", len(items))
	}
	seen := map[int64]bool{}
	for _, it := range items {
		if seen[it.Seq] {
			t.Fatal("dup seq")
		}
		seen[it.Seq] = true
	}
}

func TestRecoverInterrupted(t *testing.T) {
	st, ctx := setup(t)
	tid := threadID(t, st, ctx)
	_, err := st.AppendItem(ctx, Item{ThreadID: tid, Kind: domain.KindToolCall, Origin: domain.OriginModel, ModelRole: domain.RoleAssistant, Vis: 3, Status: "in_progress", Payload: map[string]any{"name": "sh", "args_json": "{}", "call_id": "c9"}})
	if err != nil {
		t.Fatal(err)
	}
	seeds, err := st.RecoverInterrupted(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(seeds) != 1 {
		t.Fatalf("expected 1 seed, got %d", len(seeds))
	}
	items, _ := st.ListItems(ctx, tid, 0, 100)
	if items[0].Status != "interrupted" {
		t.Fatal("not interrupted")
	}
}

func TestCASApproval(t *testing.T) {
	st, ctx := setup(t)
	tid := threadID(t, st, ctx)
	if err := st.CreateApproval(ctx, "a1", tid, "edit", "tool", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	ok, _ := st.CASApproval(ctx, "a1", "pending", "approved", map[string]any{})
	if !ok {
		t.Fatal("cas should win")
	}
	ok2, _ := st.CASApproval(ctx, "a1", "pending", "denied", map[string]any{})
	if ok2 {
		t.Fatal("second cas should lose")
	}
}

func TestSearch(t *testing.T) {
	st, ctx := setup(t)
	tid := threadID(t, st, ctx)
	_, _ = st.AppendItem(ctx, Item{ThreadID: tid, Kind: domain.KindUserMessage, Origin: domain.OriginUser, ModelRole: domain.RoleUser, Vis: 15, Status: "completed", Payload: map[string]any{"text": "hello nekomata world"}})
	hits, err := st.SearchItems(ctx, "nekomata", nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("expected 1 hit, got %d", len(hits))
	}
}
