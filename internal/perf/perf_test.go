package perf

import (
	"context"
	"fmt"
	"testing"

	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/provider"
	"nekomata/internal/store"
)

// Fixtures mirror internal/store/bench_test.go and
// internal/ctxeng/bench_test.go exactly (10k items, same payload shapes)
// so the gate measures the same operations the informational benchmarks
// report.

func seedStore10k(tb testing.TB, st store.Store, tid string) {
	tb.Helper()
	ctx := context.Background()
	turn := "t-perfgate"
	if err := st.CreateTurn(ctx, store.Turn{ID: turn, ThreadID: tid, Status: "completed", StartedAt: 1}); err != nil {
		tb.Fatal(err)
	}
	batch := make([]store.Item, 0, 10000)
	for i := 0; i < 10000; i++ {
		batch = append(batch, store.Item{
			ThreadID: tid, TurnID: &turn,
			Kind: domain.KindUserMessage, Origin: domain.OriginUser,
			ModelRole: domain.RoleUser, Vis: 15, Status: "completed",
			Payload: map[string]any{"text": fmt.Sprintf("bench line %d keyword-alpha payload", i)},
		})
	}
	if _, err := st.AppendItems(ctx, batch); err != nil {
		tb.Fatal(err)
	}
}

func seedCtxeng10k(tb testing.TB, st store.Store, tid string) {
	tb.Helper()
	ctx := context.Background()
	turn := "turn-perfgate"
	if err := st.CreateTurn(ctx, store.Turn{ID: turn, ThreadID: tid, Status: "completed", StartedAt: 1}); err != nil {
		tb.Fatal(err)
	}
	batch := make([]domain.Item, 0, 10000)
	for i := 0; i < 10000; i++ {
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
		tb.Fatal(err)
	}
}

func openGateStore(tb testing.TB, seed func(testing.TB, store.Store, string)) (store.Store, context.Context, string) {
	tb.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { st.Close() })
	ctx := context.Background()
	if err := st.CreateProject(ctx, "p", "P", "."); err != nil {
		tb.Fatal(err)
	}
	tid := string(domain.NewID())
	th := store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1}
	if err := st.CreateThread(ctx, th); err != nil {
		tb.Fatal(err)
	}
	seed(tb, st, tid)
	return st, ctx, tid
}

// TestFrozenBaseline runs each frozen baseline through testing.Benchmark
// and fails on ceiling breach. This is the CI gate: unlike the
// informational Benchmark* in store/ctxeng (report-only by design), a
// breach here fails `go test ./...`.
func TestFrozenBaseline(t *testing.T) {
	// Build the ctxeng projection input once (same paging as the bench).
	cst, cctx, ctid := openGateStore(t, seedCtxeng10k)
	_ = cctx
	citems := make([]domain.Item, 0, 10000)
	for after := int64(0); len(citems) < 10000; {
		page, err := cst.ListItems(context.Background(), ctid, after, 200)
		if err != nil || len(page) == 0 {
			t.Fatalf("fixture: %d %v", len(citems), err)
		}
		citems = append(citems, page...)
		after = page[len(page)-1].Seq
	}
	ce := ctxeng.New(cst)
	copts := ctxeng.BuildOpts{Caps: provider.ModelCaps{Context: 128000, ToolUse: true}}

	lst, lctx, ltid := openGateStore(t, seedStore10k)
	sst, sctx, _ := openGateStore(t, seedStore10k)
	spid := "p"

	runs := map[string]func(b *testing.B){
		"BuildRequest10k": func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := ce.BuildRequest(ctid, citems, copts); err != nil {
					b.Fatal(err)
				}
			}
		},
		"ListItemsPage100": func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := lst.ListItems(lctx, ltid, 0, 100); err != nil {
					b.Fatal(err)
				}
			}
		},
		"SearchItemsLimit50": func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := sst.SearchItems(sctx, "keyword-alpha", &spid, 50); err != nil {
					b.Fatal(err)
				}
			}
		},
	}

	for _, c := range Baselines {
		fn, ok := runs[c.Name]
		if !ok {
			t.Fatalf("baseline %q has no benchmark body", c.Name)
		}
		res := testing.Benchmark(fn)
		t.Logf("%s: %d ns/op, %d allocs/op (ceiling %d ns/op, %d allocs/op, N=%d)",
			c.Name, res.NsPerOp(), res.AllocsPerOp(), c.MaxNsPerOp, c.MaxAllocsPerOp, res.N)
		if res.NsPerOp() > c.MaxNsPerOp {
			t.Errorf("baseline %s breached time ceiling: %d ns/op > %d ns/op",
				c.Name, res.NsPerOp(), c.MaxNsPerOp)
		}
		if res.AllocsPerOp() > c.MaxAllocsPerOp {
			t.Errorf("baseline %s breached allocs ceiling: %d > %d",
				c.Name, res.AllocsPerOp(), c.MaxAllocsPerOp)
		}
	}
}
