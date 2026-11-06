package store

import (
	"context"
	"fmt"
	"testing"

	"nekomata/internal/domain"
)

// Storage baselines (Plan 17 §5 / 03 §8): 10k item load and FTS LIMIT50.
// Report-only companions to the frozen gate in internal/perf
// (TestFrozenBaseline): tune and inspect here, enforce there.
func seedItems10k(b *testing.B, st Store, tid string) {
	b.Helper()
	ctx := context.Background()
	turn := "t-bench"
	if err := st.CreateTurn(ctx, Turn{ID: turn, ThreadID: tid, Status: "completed", StartedAt: 1}); err != nil {
		b.Fatal(err)
	}
	batch := make([]Item, 0, 10000)
	for i := 0; i < 10000; i++ {
		batch = append(batch, Item{
			ThreadID: tid, TurnID: &turn,
			Kind: domain.KindUserMessage, Origin: domain.OriginUser,
			ModelRole: domain.RoleUser, Vis: 15, Status: "completed",
			Payload: map[string]any{"text": fmt.Sprintf("bench line %d keyword-alpha payload", i)},
		})
	}
	if _, err := st.AppendItems(ctx, batch); err != nil {
		b.Fatal(err)
	}
}

func openBenchStore(b *testing.B) (Store, context.Context, string) {
	b.Helper()
	st, err := OpenMemory()
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	if err := st.CreateProject(ctx, "p", "P", "."); err != nil {
		b.Fatal(err)
	}
	tid := string(domain.NewID())
	th := Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1}
	if err := st.CreateThread(ctx, th); err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { st.Close() })
	seedItems10k(b, st, tid)
	return st, ctx, tid
}

func BenchmarkListItemsPage(b *testing.B) {
	st, ctx, tid := openBenchStore(b)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := st.ListItems(ctx, tid, 0, 100); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSearchItemsLimit50(b *testing.B) {
	st, ctx, tid := openBenchStore(b)
	_ = tid
	pid := "p"
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := st.SearchItems(ctx, "keyword-alpha", &pid, 50); err != nil {
			b.Fatal(err)
		}
	}
}
