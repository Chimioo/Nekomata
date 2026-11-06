package ctxeng

import (
	"context"
	"fmt"
	"testing"

	"nekomata/internal/domain"
	"nekomata/internal/provider"
	"nekomata/internal/store"
)

// Baseline fixtures: 10k history items (Plan 17 §5 / 03 §8). Report-only
// companion to the frozen gate in internal/perf (TestFrozenBaseline):
// tune and inspect here, enforce there.
func seedBulk(t *testing.B, st store.Store, tid string, n int) {
	t.Helper()
	ctx := context.Background()
	turn := "turn-bulk"
	if err := st.CreateTurn(ctx, store.Turn{ID: turn, ThreadID: tid, Status: "completed", StartedAt: 1}); err != nil {
		t.Fatal(err)
	}
	batch := make([]domain.Item, 0, n)
	for i := 0; i < n; i++ {
		kind := domain.KindUserMessage
		origin := domain.OriginUser
		role := domain.RoleUser
		if i%2 == 1 {
			kind = domain.KindAssistantMessage
			origin = domain.OriginModel
			role = domain.RoleAssistant
		}
		batch = append(batch, domain.Item{
			ThreadID: tid, TurnID: &turn,
			Kind: kind, Origin: origin,
			ModelRole: role, Vis: int(domain.VisModel | domain.VisUI), Status: "completed",
			Payload: map[string]any{"text": fmt.Sprintf("bulk message %d with some payload text to project", i)},
		})
	}
	if _, err := st.AppendItems(ctx, batch); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkBuildRequest10k(b *testing.B) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	seedBulk(b, st, tid, 10000)
	items := make([]domain.Item, 0, 10000)
	for after := int64(0); len(items) < 10000; {
		page, err := st.ListItems(ctx, tid, after, 200)
		if err != nil || len(page) == 0 {
			b.Fatalf("fixture: %d %v", len(items), err)
		}
		items = append(items, page...)
		after = page[len(page)-1].Seq
	}
	e := New(st)
	opts := BuildOpts{Caps: provider.ModelCaps{Context: 128000, ToolUse: true}}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := e.BuildRequest(tid, items, opts); err != nil {
			b.Fatal(err)
		}
	}
}
