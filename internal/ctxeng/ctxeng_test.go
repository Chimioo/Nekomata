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

// Parallel tool calls from one model response must project to a single
// assistant(tool_calls) message followed by tool results. Emitting one
// assistant message per call produces assistant,assistant,tool,tool, which
// strict upstreams reject ("messages[N] has tool calls with no result
// before messages[N+1]").
func TestBuildRequestGroupsParallelToolCalls(t *testing.T) {
	st, _ := store.OpenMemory()
	e := New(st)
	call := func(seq int64, id, callID, name string) domain.Item {
		return domain.Item{ID: id, Seq: seq, Kind: domain.KindToolCall, Origin: domain.OriginModel, ModelRole: domain.RoleAssistant, Vis: 3, Status: "completed", Payload: map[string]any{"name": name, "args_json": "{}", "call_id": callID}}
	}
	result := func(seq int64, id, callID string) domain.Item {
		return domain.Item{ID: id, Seq: seq, Kind: domain.KindToolResult, Origin: domain.OriginTool, ModelRole: domain.RoleTool, Vis: 3, Status: "completed", Payload: map[string]any{"call_id": callID, "name": "t", "ok": true, "text": "r-" + callID}}
	}
	items := []domain.Item{
		{ID: "u", Seq: 1, Kind: domain.KindUserMessage, Origin: domain.OriginUser, ModelRole: domain.RoleUser, Vis: 15, Status: "completed", Payload: map[string]any{"text": "hi"}},
		call(2, "c1", "call-1", "t"),
		call(3, "c2", "call-2", "t"),
		result(4, "r1", "call-1"),
		result(5, "r2", "call-2"),
	}
	req, err := e.BuildRequest("th", items, BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) != 4 {
		t.Fatalf("expected 4 wire msgs (user + grouped call + 2 results), got %d: %+v", len(req.Messages), req.Messages)
	}
	got := req.Messages[1]
	if len(got.ToolCalls) != 2 || got.ToolCalls[0].CallID != "call-1" || got.ToolCalls[1].CallID != "call-2" {
		t.Fatalf("calls not grouped in order: %+v", got.ToolCalls)
	}
	for i, m := range req.Messages {
		if len(m.ToolCalls) > 0 && i+1 < len(req.Messages) && len(req.Messages[i+1].ToolCalls) > 0 {
			t.Fatalf("consecutive assistant tool_calls at %d/%d", i, i+1)
		}
		if req.Messages[i].ToolResult != nil {
			t.Logf("msg %d tool result for %s", i, req.Messages[i].ToolResult.CallID)
		}
	}
}

// A persisted pre-fix split (named fragment with empty args plus a
// nameless fragment carrying the args) must replay as one call; the
// phantom's own result drops as an orphan.
func TestBuildRequestFoldsPersistedSplitPair(t *testing.T) {
	st, _ := store.OpenMemory()
	e := New(st)
	items := []domain.Item{
		{ID: "u", Seq: 1, Kind: domain.KindUserMessage, Origin: domain.OriginUser, ModelRole: domain.RoleUser, Vis: 15, Status: "completed", Payload: map[string]any{"text": "hi"}},
		{ID: "c1", Seq: 2, Kind: domain.KindToolCall, Origin: domain.OriginModel, ModelRole: domain.RoleAssistant, Vis: 3, Status: "completed", Payload: map[string]any{"name": "glob", "args_json": "", "call_id": "call-1"}},
		{ID: "c2", Seq: 3, Kind: domain.KindToolCall, Origin: domain.OriginModel, ModelRole: domain.RoleAssistant, Vis: 3, Status: "completed", Payload: map[string]any{"name": "", "args_json": "{\"pattern\": \"*\"}", "call_id": "idx-0"}},
		{ID: "r1", Seq: 4, Kind: domain.KindToolResult, Origin: domain.OriginTool, ModelRole: domain.RoleTool, Vis: 3, Status: "completed", Payload: map[string]any{"call_id": "call-1", "name": "glob", "ok": false, "text": "", "error": "pattern required"}},
		{ID: "r2", Seq: 5, Kind: domain.KindToolResult, Origin: domain.OriginTool, ModelRole: domain.RoleTool, Vis: 3, Status: "completed", Payload: map[string]any{"call_id": "idx-0", "name": "", "ok": false, "text": "", "error": "denied: readonly mode"}},
	}
	req, err := e.BuildRequest("th", items, BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) != 3 {
		t.Fatalf("expected 3 wire msgs (user + folded call + 1 result), got %d: %+v", len(req.Messages), req.Messages)
	}
	got := req.Messages[1]
	if len(got.ToolCalls) != 1 {
		t.Fatalf("split pair must fold to 1 call, got %+v", got.ToolCalls)
	}
	if got.ToolCalls[0].Name != "glob" || got.ToolCalls[0].CallID != "call-1" || got.ToolCalls[0].ArgsJSON != "{\"pattern\": \"*\"}" {
		t.Fatalf("bad fold: %+v", got.ToolCalls[0])
	}
	res := req.Messages[2].ToolResult
	if res == nil || res.CallID != "call-1" {
		t.Fatalf("expected surviving result for call-1, got %+v", req.Messages[2])
	}
}

// A partially missing result still synthesizes exactly one interrupted
// message, placed right after the grouped assistant message.
func TestBuildRequestGroupsCallsWithOneMissingResult(t *testing.T) {
	st, _ := store.OpenMemory()
	e := New(st)
	items := []domain.Item{
		{ID: "u", Seq: 1, Kind: domain.KindUserMessage, Origin: domain.OriginUser, ModelRole: domain.RoleUser, Vis: 15, Status: "completed", Payload: map[string]any{"text": "hi"}},
		{ID: "c1", Seq: 2, Kind: domain.KindToolCall, Origin: domain.OriginModel, ModelRole: domain.RoleAssistant, Vis: 3, Status: "completed", Payload: map[string]any{"name": "t", "args_json": "{}", "call_id": "call-1"}},
		{ID: "c2", Seq: 3, Kind: domain.KindToolCall, Origin: domain.OriginModel, ModelRole: domain.RoleAssistant, Vis: 3, Status: "completed", Payload: map[string]any{"name": "t", "args_json": "{}", "call_id": "call-2"}},
		{ID: "r1", Seq: 4, Kind: domain.KindToolResult, Origin: domain.OriginTool, ModelRole: domain.RoleTool, Vis: 3, Status: "completed", Payload: map[string]any{"call_id": "call-1", "name": "t", "ok": true, "text": "r"}},
	}
	req, err := e.BuildRequest("th", items, BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) != 4 {
		t.Fatalf("expected 4 wire msgs (user + grouped call + synth + real), got %d", len(req.Messages))
	}
	if len(req.Messages[1].ToolCalls) != 2 {
		t.Fatalf("calls not grouped: %+v", req.Messages[1].ToolCalls)
	}
	synth := req.Messages[2].ToolResult
	if synth == nil || synth.CallID != "call-2" || synth.OK {
		t.Fatalf("expected synthesized interrupted result for call-2, got %+v", req.Messages[2])
	}
}
