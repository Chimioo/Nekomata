package agent

import (
	"context"
	"strings"
	"sync"
	"testing"

	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

type scriptedProvider struct {
	mu    sync.Mutex
	reqs  [][]provider.ToolDef
	steps [][]provider.ToolCallFrag
	text  string
	n     int
}

func (s *scriptedProvider) Stream(ctx context.Context, req provider.ModelRequest) (<-chan provider.StreamEvent, error) {
	s.mu.Lock()
	cp := make([]provider.ToolDef, len(req.Tools))
	copy(cp, req.Tools)
	s.reqs = append(s.reqs, cp)
	idx := s.n
	s.n++
	s.mu.Unlock()
	ch := make(chan provider.StreamEvent, 16)
	go func() {
		defer close(ch)
		if idx < len(s.steps) {
			for _, tc := range s.steps[idx] {
				tc := tc
				ch <- provider.StreamEvent{Kind: "tool_call_done", CallID: tc.CallID, ToolCall: &tc}
			}
		} else if s.text != "" {
			ch <- provider.StreamEvent{Kind: "text_delta", Text: s.text}
		}
		ch <- provider.StreamEvent{Kind: "usage", Usage: &provider.Usage{InTok: 10, OutTok: 5}}
		ch <- provider.StreamEvent{Kind: "done"}
	}()
	return ch, nil
}

func (s *scriptedProvider) Capabilities(string) provider.ModelCaps {
	return provider.ModelCaps{Context: 128000, MaxOutput: 4096, ToolUse: true}
}
func (s *scriptedProvider) Family() string { return "fake" }

type scriptHub struct{ p provider.Provider }

func (h *scriptHub) Get(_, _ string) (provider.Provider, error) { return h.p, nil }
func (h *scriptHub) List() []provider.Info { return []provider.Info{{ID: "fake", Models: []string{"m"}}} }

func bigRegistry(t *testing.T, n int) (*tool.DynamicRegistry, string) {
	t.Helper()
	reg := tool.NewDynamic()
	targetSchema := `{"type":"object","properties":{"x":{"type":"integer"}},"required":["x"]}`
	targetName := "mcp__srv__target"
	for i := 0; i < n; i++ {
		name := "mcp__srv__tool_" + strings.Repeat("x", 4) + itoa2(i)
		schema := strings.Repeat("s", 2000)
		if err := reg.Register(tool.Tool{Name: name, Description: "filler tool " + name, SchemaJSON: schema}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := reg.Register(tool.Tool{Name: targetName, Description: "target tool for staged test", SchemaJSON: targetSchema},
		func(ctx context.Context, c tool.Call) (tool.Result, error) {
			return tool.Result{CallID: c.CallID, Name: c.Name, OK: true, Text: "target-ok"}, nil
		}); err != nil {
		t.Fatal(err)
	}
	if !tool.NeedsStaging(reg.List()) {
		t.Fatalf("fixture must exceed budget, got %d tokens", tool.TotalTokens(reg.List()))
	}
	return reg, targetName
}

func itoa2(i int) string {
	if i == 0 {
		return "00"
	}
	s := ""
	for i > 0 {
		s = string(rune('0'+i%10)) + s
		i /= 10
	}
	if len(s) < 2 {
		s = "0" + s
	}
	return s
}

func TestStagedFlowSearchExpandThenCall(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	reg, target := bigRegistry(t, 30)
	sp := &scriptedProvider{
		text: "done",
		steps: [][]provider.ToolCallFrag{
			{{CallID: "c1", Name: "tool_search", ArgsJSON: `{"query":"target"}`}},
			{{CallID: "c2", Name: "tool_expand", ArgsJSON: `{"name":"` + target + `"}`}},
			{{CallID: "c3", Name: target, ArgsJSON: `{"x":1}`}},
		},
	}
	rt := New(st, ctxeng.New(st), &scriptHub{p: sp}, reg)
	rt.PermMode = "auto"
	if _, err := rt.StartTurn(ctx, tid, "go", StartOpts{ProviderID: "fake", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if len(sp.reqs) < 4 {
		t.Fatalf("expected >=4 model requests, got %d", len(sp.reqs))
	}
	// First request must be staged: target schema stripped, meta tools present.
	var firstTarget *provider.ToolDef
	hasSearch, hasExpand := false, false
	for i := range sp.reqs[0] {
		d := &sp.reqs[0][i]
		if d.Name == target {
			firstTarget = d
		}
		if d.Name == "tool_search" {
			hasSearch = true
		}
		if d.Name == "tool_expand" {
			hasExpand = true
		}
	}
	if !hasSearch || !hasExpand {
		t.Fatal("staged request must advertise tool_search/tool_expand")
	}
	if firstTarget == nil {
		t.Fatal("target tool missing from staged request")
	}
	if firstTarget.SchemaJSON != "" {
		t.Fatalf("unexpanded target schema must be stripped, got len=%d", len(firstTarget.SchemaJSON))
	}
	// After expand, the next request must carry the full schema.
	var laterTarget *provider.ToolDef
	for _, req := range sp.reqs[2:] {
		for i := range req {
			if req[i].Name == target && req[i].SchemaJSON != "" {
				laterTarget = &req[i]
			}
		}
	}
	if laterTarget == nil {
		t.Fatal("expanded target schema must appear in a later request")
	}
	if !strings.Contains(laterTarget.SchemaJSON, `"x"`) {
		t.Fatalf("expanded schema wrong: %q", laterTarget.SchemaJSON)
	}
	// Tool results must be recorded.
	items, _ := st.ListItems(ctx, tid, 0, 200)
	var searchOK, expandOK, targetOK bool
	for _, it := range items {
		if it.Kind != domain.KindToolResult {
			continue
		}
		name, _ := it.Payload["name"].(string)
		ok, _ := it.Payload["ok"].(bool)
		text, _ := it.Payload["text"].(string)
		switch name {
		case "tool_search":
			if ok && strings.Contains(text, target) {
				searchOK = true
			}
		case "tool_expand":
			if ok && strings.Contains(text, `"x"`) {
				expandOK = true
			}
		case target:
			if ok && strings.Contains(text, "target-ok") {
				targetOK = true
			}
		}
	}
	if !searchOK || !expandOK || !targetOK {
		t.Fatalf("tool results missing: search=%v expand=%v target=%v", searchOK, expandOK, targetOK)
	}
	// Staged notice must be emitted.
	foundNotice := false
	for _, it := range items {
		if it.Kind == domain.KindNotice {
			if tx, _ := it.Payload["text"].(string); strings.Contains(tx, "staged") {
				foundNotice = true
			}
		}
	}
	if !foundNotice {
		t.Fatal("expected staged-budget notice")
	}
}

func TestBuildModelToolsUnderBudget(t *testing.T) {
	all := []tool.Tool{
		{Name: "read", Description: "read files", SchemaJSON: `{"type":"object"}`},
		{Name: "write", Description: "write files", SchemaJSON: `{"type":"object"}`},
	}
	wire, staged := buildModelTools(all, nil)
	if staged {
		t.Fatal("small catalog must not stage")
	}
	if len(wire) != 2 {
		t.Fatalf("small catalog must pass through, got %d", len(wire))
	}
	for _, w := range wire {
		if w.Name == "tool_search" || w.Name == "tool_expand" {
			t.Fatal("meta tools must not appear under budget")
		}
		if w.SchemaJSON == "" {
			t.Fatalf("under-budget schema must be kept for %s", w.Name)
		}
	}
}
