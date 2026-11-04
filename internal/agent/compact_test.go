package agent

import (
	"context"
	"testing"

	"nekomata/internal/domain"
	"nekomata/internal/provider"
	"nekomata/internal/store"
)

func seedCompactable(t *testing.T, rt *Runtime, tid string) {
	t.Helper()
	ctx := context.Background()
	for _, turn := range []string{"cA", "cB"} {
		if err := rt.st.CreateTurn(ctx, store.Turn{ID: turn, ThreadID: tid, Status: "completed", StartedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 6; i++ {
		turn := "cA"
		if i >= 4 {
			turn = "cB"
		}
		if _, err := rt.st.AppendItem(ctx, store.Item{
			ThreadID: tid, TurnID: &turn,
			Kind: domain.KindUserMessage, Origin: domain.OriginUser,
			ModelRole: domain.RoleUser, Vis: 15, Status: "completed",
			Payload: map[string]any{"text": "compact me number for manual trigger"},
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCompactThreadService(t *testing.T) {
	rt, tid := makeRuntime(t, &provider.FakeProvider{Text: "done"}, nil)
	svc := NewService(rt)
	seedCompactable(t, rt, tid)
	var events []struct {
		thread, method string
	}
	svc.Subscribe("t1", func(threadID, method string, _ map[string]any) {
		events = append(events, struct {
			thread, method string
		}{threadID, method})
	})
	it, err := svc.CompactThread(tid, "ship it")
	if err != nil {
		t.Fatal(err)
	}
	if it.Kind != domain.KindCompaction {
		t.Fatalf("kind: %s", it.Kind)
	}
	if len(events) != 1 || events[0].method != "item/completed" || events[0].thread != tid {
		t.Fatalf("broadcast: %+v", events)
	}
	items, _ := rt.st.ListItems(context.Background(), tid, 0, 4000)
	covered := 0
	for _, x := range items {
		if x.SupersededBy != nil {
			covered++
		}
	}
	if covered == 0 {
		t.Fatal("manual compaction must supersede the covered range")
	}
}

func TestCompactThreadEmptyFails(t *testing.T) {
	rt, tid := makeRuntime(t, &provider.FakeProvider{Text: "done"}, nil)
	svc := NewService(rt)
	if _, err := svc.CompactThread(tid, ""); err == nil {
		t.Fatal("nothing to cover must error")
	}
}
