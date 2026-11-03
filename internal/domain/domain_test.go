package domain

import (
	"testing"
)

func TestKindTableCoversAll(t *testing.T) {
	if len(Kinds()) != 18 {
		t.Fatalf("expected 18 kinds, got %d", len(Kinds()))
	}
	for _, k := range Kinds() {
		if _, ok := DefaultVis(k); !ok {
			t.Fatalf("missing vis for %s", k)
		}
	}
}

func TestValidateItemLegal(t *testing.T) {
	cases := []Item{
		{Kind: KindUserMessage, Origin: OriginUser, ModelRole: RoleUser, Vis: 15, Status: "completed", Payload: map[string]any{"text": "hi"}},
		{Kind: KindToolCall, Origin: OriginModel, ModelRole: RoleAssistant, Vis: 3, Status: "completed", Payload: map[string]any{"name": "x", "args_json": "{}", "call_id": "c1"}},
		{Kind: KindToolResult, Origin: OriginTool, ModelRole: RoleTool, Vis: 3, Status: "completed", Payload: map[string]any{"call_id": "c1", "name": "x", "ok": true, "text": "ok"}},
		{Kind: KindNotice, Origin: OriginSystem, ModelRole: RoleNone, Vis: 2, Status: "completed", Payload: map[string]any{"level": "info", "text": "n"}},
	}
	for _, it := range cases {
		if err := ValidateItem(it); err != nil {
			t.Fatalf("%s should be legal: %v", it.Kind, err)
		}
	}
}

func TestValidateItemOriginMismatch(t *testing.T) {
	it := Item{Kind: KindUserMessage, Origin: OriginModel, ModelRole: RoleUser, Vis: 15, Status: "completed", Payload: map[string]any{"text": "hi"}}
	if err := ValidateItem(it); err == nil {
		t.Fatal("expected origin mismatch error")
	}
}

func TestSortIdempotent(t *testing.T) {
	a := int64(10)
	items := []Item{
		{ID: "b", Seq: 2, Kind: KindUserMessage, Origin: OriginUser, ModelRole: RoleUser, Vis: 15, Status: "completed", Payload: map[string]any{"text": "b"}},
		{ID: "a", Seq: 1, Kind: KindUserMessage, Origin: OriginUser, ModelRole: RoleUser, Vis: 15, Status: "completed", Payload: map[string]any{"text": "a"}},
		{ID: "c", Seq: 3, Kind: KindCompaction, Origin: OriginCompaction, ModelRole: RoleUser, Vis: 3, Status: "completed", AnchorSeq: &a, AnchorAfter: true, Payload: map[string]any{"summary": "s", "covers": []int{1, 2}, "anchor_seq": 10}},
	}
	once := SortForProjection(items)
	twice := SortForProjection(once)
	for i := range once {
		if once[i].ID != twice[i].ID {
			t.Fatal("sort not idempotent")
		}
	}
}

func TestEscapeFragment(t *testing.T) {
	in := "x <nekomata:fragment kind=y> z </nekomata> end"
	out := EscapeFragment(in)
	if out == in {
		t.Fatal("expected escaping")
	}
}

func TestNewIDUnique(t *testing.T) {
	a, b := NewID(), NewID()
	if a == b {
		t.Fatal("ids equal")
	}
	if !ValidID(string(a)) {
		t.Fatal("invalid id")
	}
}
