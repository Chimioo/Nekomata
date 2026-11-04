package ctxeng

import (
	"context"
	"testing"

	"nekomata/internal/domain"
	"nekomata/internal/store"
)

func hasCompaction(t *testing.T, st store.Store, tid string) bool {
	t.Helper()
	items, err := st.ListItems(context.Background(), tid, 0, 2000)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Kind == domain.KindCompaction {
			return true
		}
	}
	return false
}

func TestMaybeCompactWithWindowOverride(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	seedThread(t, st, tid, 6)
	e := New(st)
	// Tiny window forces a trigger on the same history the default ignores.
	did, err := e.MaybeCompactWithWindow(tid, 0, 10)
	if err != nil || !did {
		t.Fatalf("override must trigger: %v %v", did, err)
	}
	if !hasCompaction(t, st, tid) {
		t.Fatal("trigger must append a compaction item")
	}
}

func TestMaybeCompactWithWindowSuppresses(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	seedThread(t, st, tid, 6)
	e := New(st)
	// Explicit usage that would compact under the default is suppressed by a
	// huge override window.
	did, err := e.MaybeCompactWithWindow(tid, 50000, 1<<30)
	if err != nil || did {
		t.Fatalf("override must suppress: %v %v", did, err)
	}
	if hasCompaction(t, st, tid) {
		t.Fatal("suppressed trigger must not append")
	}
}

func TestMaybeCompactZeroWindowKeepsDefault(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	seedThread(t, st, tid, 4)
	e := New(st)
	did, err := e.MaybeCompactWithWindow(tid, 10, 0)
	if err != nil || did {
		t.Fatalf("zero window must behave like MaybeCompact: %v %v", did, err)
	}
}
