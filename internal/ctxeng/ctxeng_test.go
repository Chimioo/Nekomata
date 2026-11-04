package ctxeng

import (
	"testing"

	"nekomata/internal/domain"
	"nekomata/internal/store"
)

func TestBuildRequestFilterAndMerge(t *testing.T) {
	st, _ := store.OpenMemory()
	e := New(st)
	items := []domain.Item{
		{ID: "1", Seq: 1, Kind: domain.KindUserMessage, Origin: domain.OriginUser, ModelRole: domain.RoleUser, Vis: 15, Status: "completed", Payload: map[string]any{"text": "a"}},
		{ID: "2", Seq: 2, Kind: domain.KindUserMessage, Origin: domain.OriginUser, ModelRole: domain.RoleUser, Vis: 15, Status: "completed", Payload: map[string]any{"text": "b"}},
		{ID: "3", Seq: 3, Kind: domain.KindNotice, Origin: domain.OriginSystem, ModelRole: domain.RoleNone, Vis: 2, Status: "completed", Payload: map[string]any{"level": "info", "text": "n"}},
		{ID: "4", Seq: 4, Kind: domain.KindToolCall, Origin: domain.OriginModel, ModelRole: domain.RoleAssistant, Vis: 3, Status: "completed", Payload: map[string]any{"name": "t", "args_json": "{}", "call_id": "c1"}},
	}
	req, err := e.BuildRequest("th", items, BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) != 3 {
		t.Fatalf("expected 3 wire msgs (merged user + call + repaired result), got %d", len(req.Messages))
	}
	if req.Messages[0].Text != "a\n\nb" {
		t.Fatalf("merge failed: %q", req.Messages[0].Text)
	}
	if req.Messages[2].ToolResult == nil || req.Messages[2].ToolResult.OK {
		t.Fatalf("orphan tool_call should get interrupted result: %+v", req.Messages[2])
	}
}

func TestEstimateTokens(t *testing.T) {
	if EstimateTokens("abcd") != 1 {
		t.Fatal("estimate wrong")
	}
	if EstimateTokens("") != 0 {
		t.Fatal("empty should be 0")
	}
}
