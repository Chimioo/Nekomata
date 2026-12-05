package store

import (
	"testing"

	"nekomata/internal/domain"
)

// Pinned items (payload.pinned=true) must never be covered by compaction
// (Plan 05 §5.2); sqlite and memory backends share this contract.
func TestMarkSupersededSkipsPinned(t *testing.T) {
	st, ctx, tid := openExtended(t)
	defer st.Close()
	mk := func(text string, pinned bool) {
		t.Helper()
		payload := map[string]any{"text": text}
		if pinned {
			payload["pinned"] = true
		}
		if _, err := st.AppendItem(ctx, Item{
			ThreadID: tid, Kind: domain.KindUserMessage, Origin: domain.OriginUser,
			ModelRole: domain.RoleUser, Vis: 15, Status: "completed", Payload: payload,
		}); err != nil {
			t.Fatal(err)
		}
	}
	mk("first", false)
	mk("pinned-middle", true)
	mk("last", false)
	items, err := st.ListItems(ctx, tid, 0, 100)
	if err != nil || len(items) != 3 {
		t.Fatalf("seed: %+v %v", items, err)
	}
	anchor := items[2].Seq
	cmp, err := st.AppendItem(ctx, Item{
		ThreadID: tid, Kind: domain.KindCompaction, Origin: "compaction",
		ModelRole: domain.RoleUser, Vis: 3, Status: "completed",
		AnchorSeq: &anchor, AnchorAfter: true,
		Payload: map[string]any{"summary": "cover", "covers": []int64{items[0].Seq, anchor}, "anchor_seq": anchor},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkSuperseded(ctx, tid, items[0].Seq, items[2].Seq, cmp.ID); err != nil {
		t.Fatal(err)
	}
	got, err := st.ListItems(ctx, tid, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range got {
		if it.ID == cmp.ID {
			continue
		}
		text, _ := it.Payload["text"].(string)
		switch text {
		case "pinned-middle":
			if it.SupersededBy != nil {
				t.Fatal("pinned item must stay visible")
			}
		case "first", "last":
			if it.SupersededBy == nil || *it.SupersededBy != cmp.ID {
				t.Fatalf("unpinned item %q must be covered", text)
			}
		}
	}
}
