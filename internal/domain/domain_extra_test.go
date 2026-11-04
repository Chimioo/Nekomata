package domain

import (
	"strings"
	"testing"
)

func validItem(kind string) Item {
	role := RoleNone
	origin := OriginSystem
	vis := int(VisUI)
	switch kind {
	case KindUserMessage:
		role, origin, vis = RoleUser, OriginUser, 15
	case KindAssistantMessage:
		role, origin, vis = RoleAssistant, OriginModel, 7
	case KindToolCall:
		role, origin, vis = RoleAssistant, OriginModel, 3
	case KindToolResult:
		role, origin, vis = RoleTool, OriginTool, 3
	}
	it := Item{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", ThreadID: "t", Seq: 1, Kind: kind,
		Origin: origin, ModelRole: role, Vis: vis, Status: "completed"}
	switch kind {
	case KindUserMessage, KindAssistantMessage, KindSteering:
		it.Payload = map[string]any{"text": "x"}
	case KindToolCall:
		it.Payload = map[string]any{"name": "read", "args_json": "{}", "call_id": "c1"}
	case KindToolResult:
		it.Payload = map[string]any{"call_id": "c1", "name": "read", "ok": true, "text": "ok"}
	}
	return it
}

func TestValidateKindTable(t *testing.T) {
	for _, k := range Kinds() {
		it := validItem(k)
		if it.Kind == "" {
			continue
		}
		// Fill required payloads for kinds not covered by validItem.
		switch k {
		case KindCompaction:
			it.Origin = OriginCompaction
			it.ModelRole = RoleUser
			it.Vis = int(VisModel | VisUI)
			it.Payload = map[string]any{"summary": "s", "covers": []int64{1, 1}, "anchor_seq": int64(1)}
			it.AnchorSeq = ptrInt64(1)
			it.AnchorAfter = true
		case KindMemoryInjection:
			it.Origin, it.ModelRole, it.Vis = OriginMemory, RoleUser, 3
			it.Payload = map[string]any{"text": "m"}
		case KindEnvironmentContext:
			it.ModelRole, it.Vis = RoleUser, 1
			it.Payload = map[string]any{"cwd": ".", "os": "x", "shell": "sh", "date": "d", "sandbox": "none", "executor_id": "local"}
		case KindHookInjection:
			it.Origin, it.ModelRole, it.Vis = OriginHook, RoleUser, 3
			it.Payload = map[string]any{"hook": "h", "event": "e", "text": "t"}
		case KindSystemReminder:
			it.ModelRole, it.Vis = RoleUser, 1
			it.Payload = map[string]any{"text": "t", "policy": "once"}
		case KindSteering:
			it.Origin, it.ModelRole, it.Vis = OriginUser, RoleUser, 15
		case KindReasoning:
			it.Origin, it.ModelRole, it.Vis = OriginModel, RoleAssistant, 3
			it.Payload = map[string]any{"text": "why", "provider": "anthropic"}
		case KindNotice:
			it.Payload = map[string]any{"level": "info", "text": "t"}
		case KindApprovalRecord:
			it.Payload = map[string]any{"approvalId": "a", "tool": "t", "decision": "allow", "by": "u"}
		case KindHookRun:
			it.Origin = OriginHook
			it.Payload = map[string]any{"hook": "h", "event": "e", "exitCode": 0, "latencyMs": 1, "decision": "allow"}
		case KindTurnStats:
			it.Payload = map[string]any{"tokens": map[string]any{}, "costMicro": 0, "latencyMs": 1, "steps": 1}
		case KindSkillUsed:
			it.Origin = OriginSkill
			it.Payload = map[string]any{"skill": "s", "path": "p"}
		case KindCheckpoint:
			it.Payload = map[string]any{"label": "l"}
		case KindBranchMarker:
			it.Payload = map[string]any{"fromThread": "f", "atSeq": 1}
		}
		if err := ValidateItem(it); err != nil {
			t.Fatalf("%s: %v", k, err)
		}
	}
}

func TestValidateRejectsMismatch(t *testing.T) {
	it := validItem(KindUserMessage)
	it.Origin = OriginModel
	if err := ValidateItem(it); err == nil {
		t.Fatal("origin mismatch accepted")
	}
	it = validItem(KindNotice)
	it.Vis = int(VisModel)
	if err := ValidateItem(it); err == nil {
		t.Fatal("role none with model vis accepted")
	}
	it = validItem(KindToolResult)
	it.Payload = map[string]any{"call_id": "c", "name": "n", "ok": false, "text": "body", "error": "err"}
	if err := ValidateItem(it); err == nil {
		t.Fatal("error+text accepted")
	}
	it = validItem(KindUserMessage)
	it.Status = "in_progress"
	sup := "comp"
	it.SupersededBy = &sup
	if err := ValidateItem(it); err == nil {
		t.Fatal("in_progress superseded accepted")
	}
}

func TestValidateTransition(t *testing.T) {
	old := validItem(KindAssistantMessage)
	old.Status = "in_progress"
	nw := old
	nw.Status = "completed"
	if err := ValidateTransition(old, nw); err != nil {
		t.Fatal(err)
	}
	nw.Status = "failed"
	if err := ValidateTransition(old, nw); err != nil {
		t.Fatal(err)
	}
	done := nw
	done.Status = "completed"
	if err := ValidateTransition(nw, done); err == nil {
		t.Fatal("terminal change accepted")
	}
	c := validItem(KindCompaction)
	c.Payload = map[string]any{"summary": "s", "covers": []int64{1, 1}, "anchor_seq": int64(1), "reverted": false}
	c.AnchorSeq = ptrInt64(1)
	c.AnchorAfter = true
	c2 := c
	c2.Payload = map[string]any{"summary": "s", "covers": []int64{1, 1}, "anchor_seq": int64(1), "reverted": true}
	if err := ValidateTransition(c, c2); err != nil {
		t.Fatalf("compaction revert should be allowed: %v", err)
	}
}

func TestEscapeFragmentCaseVariants(t *testing.T) {
	in := `<nekomata:fragment> </NEKOMATA:FRAGMENT> </NeKoMaTa:fRaGmEnT> <nekomata:other>`
	out := EscapeFragment(in)
	low := strings.ToLower(out)
	// The literal opening sequence and any parseable closing tag must be gone.
	if strings.Contains(low, "<nekomata:") || strings.Contains(low, "</nekomata>") || strings.Contains(low, "</nekomata:fragment") {
		t.Fatalf("tag not escaped: %s", out)
	}
	if !strings.Contains(out, "&#58;") {
		t.Fatalf("expected entity escape: %s", out)
	}
}

func TestSortForProjectionAnchor(t *testing.T) {
	items := []Item{
		{ID: "a", Seq: 3, Payload: map[string]any{}},
		{ID: "c", Seq: 5, AnchorSeq: ptrInt64(2), AnchorAfter: true, Payload: map[string]any{}},
		{ID: "b", Seq: 4, AnchorSeq: ptrInt64(2), AnchorAfter: false, Payload: map[string]any{}},
	}
	got := SortForProjection(items)
	if got[0].ID != "b" || got[1].ID != "c" || got[2].ID != "a" {
		t.Fatalf("anchor order wrong: %v %v %v", got[0].ID, got[1].ID, got[2].ID)
	}
	again := SortForProjection(got)
	for i := range got {
		if got[i].ID != again[i].ID {
			t.Fatal("sort not idempotent")
		}
	}
}

func TestCoveredBy(t *testing.T) {
	items := []Item{{Seq: 1}, {Seq: 2}, {Seq: 3}}
	got := CoveredBy(items, map[string]any{"covers": []int64{1, 2}})
	if len(got) != 2 || got[0].Seq != 1 || got[1].Seq != 2 {
		t.Fatalf("covered: %+v", got)
	}
}

func ptrInt64(v int64) *int64 { return &v }
