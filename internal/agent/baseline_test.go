package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

func baselineThread(t *testing.T, st store.Store) string {
	t.Helper()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	if err := st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	return tid
}

func TestTodoWriteRoundTrip(t *testing.T) {
	st, _ := store.OpenMemory()
	tid := baselineThread(t, st)
	sp := &scriptedProvider{
		text: "done",
		steps: [][]provider.ToolCallFrag{
			{{CallID: "c1", Name: "todowrite", ArgsJSON: `{"todos":[{"content":"a","status":"in_progress"},{"content":"b","status":"pending"}]}`}},
		},
	}
	reg := tool.NewStatic([]tool.Tool{{Name: "echo", Description: "echo"}}, nil)
	rt := New(st, ctxeng.New(st), &scriptHub{p: sp}, reg)
	rt.PermMode = "auto"
	if _, err := rt.StartTurn(context.Background(), tid, "go", StartOpts{ProviderID: "fake", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	items, _ := st.ListItems(context.Background(), tid, 0, 100)
	found := false
	for _, it := range items {
		if it.Kind != domain.KindToolResult {
			continue
		}
		name, _ := it.Payload["name"].(string)
		text, _ := it.Payload["text"].(string)
		if name == "todowrite" {
			found = true
			if !strings.Contains(text, "0/2 completed") || !strings.Contains(text, "In progress: a") {
				t.Fatalf("bad todowrite summary: %q", text)
			}
		}
	}
	if !found {
		t.Fatal("todowrite result missing")
	}
	rt.todoMu.Lock()
	defer rt.todoMu.Unlock()
	if len(rt.todos[tid]) != 2 {
		t.Fatalf("todo state not kept: %+v", rt.todos[tid])
	}
}

func TestTodoWriteValidation(t *testing.T) {
	st, _ := store.OpenMemory()
	tid := baselineThread(t, st)
	sp := &scriptedProvider{
		text: "done",
		steps: [][]provider.ToolCallFrag{
			{{CallID: "c1", Name: "todowrite", ArgsJSON: `{"todos":[{"content":"a","status":"bogus"}]}`}},
		},
	}
	reg := tool.NewStatic([]tool.Tool{{Name: "echo", Description: "echo"}}, nil)
	rt := New(st, ctxeng.New(st), &scriptHub{p: sp}, reg)
	rt.PermMode = "auto"
	if _, err := rt.StartTurn(context.Background(), tid, "go", StartOpts{ProviderID: "fake", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	items, _ := st.ListItems(context.Background(), tid, 0, 100)
	for _, it := range items {
		if it.Kind != domain.KindToolResult {
			continue
		}
		name, _ := it.Payload["name"].(string)
		if name == "todowrite" {
			ok, _ := it.Payload["ok"].(bool)
			if ok {
				t.Fatal("bad status must fail")
			}
			return
		}
	}
	t.Fatal("todowrite result missing")
}

func TestSkillOnDemand(t *testing.T) {
	st, _ := store.OpenMemory()
	tid := baselineThread(t, st)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "demo"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "demo", "SKILL.md"), []byte("# demo\nDo the thing."), 0644); err != nil {
		t.Fatal(err)
	}
	sp := &scriptedProvider{
		text: "done",
		steps: [][]provider.ToolCallFrag{
			{{CallID: "c1", Name: "skill", ArgsJSON: `{"id":"demo"}`}},
		},
	}
	reg := tool.NewStatic([]tool.Tool{{Name: "echo", Description: "echo"}}, nil)
	rt := New(st, ctxeng.New(st), &scriptHub{p: sp}, reg)
	rt.PermMode = "auto"
	rt.SkillRoots = []string{root}
	if _, err := rt.StartTurn(context.Background(), tid, "go", StartOpts{ProviderID: "fake", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	items, _ := st.ListItems(context.Background(), tid, 0, 100)
	var skillOK, usedOK bool
	for _, it := range items {
		switch it.Kind {
		case domain.KindToolResult:
			name, _ := it.Payload["name"].(string)
			text, _ := it.Payload["text"].(string)
			if name == "skill" {
				if ok, _ := it.Payload["ok"].(bool); ok && strings.Contains(text, "Do the thing.") {
					skillOK = true
				}
			}
		case domain.KindSkillUsed:
			if sk, _ := it.Payload["skill"].(string); sk == "demo" {
				usedOK = true
			}
		}
	}
	if !skillOK || !usedOK {
		t.Fatalf("skill load failed: content=%v used=%v", skillOK, usedOK)
	}
}

func TestSubagentBasic(t *testing.T) {
	st, _ := store.OpenMemory()
	tid := baselineThread(t, st)
	sp := &scriptedProvider{
		text: "child-done",
		steps: [][]provider.ToolCallFrag{
			{{CallID: "c1", Name: "subagent", ArgsJSON: `{"description":"explore","prompt":"map the repo"}`}},
		},
	}
	reg := tool.NewStatic([]tool.Tool{{Name: "echo", Description: "echo"}}, nil)
	rt := New(st, ctxeng.New(st), &scriptHub{p: sp}, reg)
	rt.PermMode = "auto"
	if _, err := rt.StartTurn(context.Background(), tid, "go", StartOpts{ProviderID: "fake", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	items, _ := st.ListItems(context.Background(), tid, 0, 100)
	found := false
	for _, it := range items {
		if it.Kind != domain.KindToolResult {
			continue
		}
		name, _ := it.Payload["name"].(string)
		text, _ := it.Payload["text"].(string)
		if name == "subagent" {
			found = true
			if ok, _ := it.Payload["ok"].(bool); !ok {
				t.Fatalf("subagent failed: %q", text)
			}
			if !strings.Contains(text, "child-done") {
				t.Fatalf("child output missing: %q", text)
			}
		}
	}
	if !found {
		t.Fatal("subagent result missing")
	}
	// Child thread must exist with the parent link.
	ths, _, err := st.ListThreads(context.Background(), "p", 100, "")
	if err != nil {
		t.Fatal(err)
	}
	childOK := false
	for _, th := range ths {
		if th.ParentThreadID != nil && *th.ParentThreadID == tid {
			childOK = true
		}
	}
	if !childOK {
		t.Fatal("child thread missing parent link")
	}
}

func TestSubagentDepthLimit(t *testing.T) {
	st, _ := store.OpenMemory()
	tid := baselineThread(t, st)
	reg := tool.NewStatic([]tool.Tool{{Name: "echo", Description: "echo"}}, nil)
	rt := New(st, ctxeng.New(st), &scriptHub{p: &scriptedProvider{}}, reg)
	rt.PermMode = "auto"
	ctx := withSubDepth(context.Background(), 1)
	tc := provider.ToolCallFrag{CallID: "c1", Name: "subagent", ArgsJSON: `{"description":"x","prompt":"y"}`}
	if err := rt.runSubagent(ctx, tid, nil, tc, "fake", "m"); err != nil {
		t.Fatal(err)
	}
	items, _ := st.ListItems(context.Background(), tid, 0, 100)
	for _, it := range items {
		if it.Kind != domain.KindToolResult {
			continue
		}
		text, _ := it.Payload["text"].(string)
		if errText, _ := it.Payload["error"].(string); strings.Contains(text+errText, "depth limit") {
			return
		}
	}
	t.Fatal("depth limit error missing")
}

func TestParallelReadonly(t *testing.T) {
	st, _ := store.OpenMemory()
	tid := baselineThread(t, st)
	var concurrent, maxSeen int64
	reg := tool.NewDynamic()
	mk := func(name string) {
		if err := reg.Register(tool.Tool{Name: name, Description: name, ReadOnly: true, Idempotent: true},
			func(ctx context.Context, c tool.Call) (tool.Result, error) {
				n := atomic.AddInt64(&concurrent, 1)
				for {
					old := atomic.LoadInt64(&maxSeen)
					if n <= old || atomic.CompareAndSwapInt64(&maxSeen, old, n) {
						break
					}
				}
				time.Sleep(200 * time.Millisecond)
				atomic.AddInt64(&concurrent, -1)
				return tool.Result{CallID: c.CallID, Name: c.Name, OK: true, Text: name + "-ok"}, nil
			}); err != nil {
			t.Fatal(err)
		}
	}
	mk("r1")
	mk("r2")
	sp := &scriptedProvider{
		text: "done",
		steps: [][]provider.ToolCallFrag{
			{
				{CallID: "c1", Name: "r1", ArgsJSON: `{}`},
				{CallID: "c2", Name: "r2", ArgsJSON: `{}`},
			},
		},
	}
	rt := New(st, ctxeng.New(st), &scriptHub{p: sp}, reg)
	rt.PermMode = "auto"
	if _, err := rt.StartTurn(context.Background(), tid, "go", StartOpts{ProviderID: "fake", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt64(&maxSeen); got < 2 {
		t.Fatalf("readonly tools must run in parallel, max concurrency=%d", got)
	}
	items, _ := st.ListItems(context.Background(), tid, 0, 100)
	var order []string
	for _, it := range items {
		if it.Kind != domain.KindToolResult {
			continue
		}
		if id, _ := it.Payload["call_id"].(string); id == "c1" || id == "c2" {
			order = append(order, id)
		}
	}
	if len(order) != 2 || order[0] != "c1" || order[1] != "c2" {
		t.Fatalf("results must回填按 call order, got %v", order)
	}
}

func TestToolGuideInSystemPrompt(t *testing.T) {
	st, _ := store.OpenMemory()
	e := ctxeng.New(st)
	req, err := e.BuildRequest("th", nil, ctxeng.BuildOpts{
		Tools: []provider.ToolDef{
			{Name: "read", Description: "read files"},
			{Name: "shell", Description: "run commands"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(req.System, "tool_guide") {
		t.Fatalf("tool_guide fragment missing: %q", req.System)
	}
	if !strings.Contains(req.System, "- read:") || !strings.Contains(req.System, "- shell:") {
		t.Fatalf("tool snippets missing: %q", req.System)
	}
	if !strings.Contains(req.System, "Read a file before editing it.") {
		t.Fatalf("tool rules missing: %q", req.System)
	}
}

func TestLoadProjectContext(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "AGENTS.md"), []byte("global rules"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "AGENTS.md"), []byte("project rules"), 0644); err != nil {
		t.Fatal(err)
	}
	out := LoadProjectContext(home, proj)
	if !strings.Contains(out, "global rules") || !strings.Contains(out, "project rules") {
		t.Fatalf("context files missing: %q", out)
	}
	if !strings.Contains(out, "project_instructions") {
		t.Fatalf("instructions not wrapped: %q", out)
	}
	if got := LoadProjectContext(t.TempDir(), t.TempDir()); got != "" {
		t.Fatalf("empty roots must yield empty context, got %q", got)
	}
}
