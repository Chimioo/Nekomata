package agent

import (
	"context"
	"strings"
	"testing"

	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/mcp"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

type fakeDir struct {
	resources []mcp.NamespacedResource
	prompts   []mcp.NamespacedPrompt
	bodies    map[string]string
	rendered  map[string]string
}

func (f *fakeDir) Resources() []mcp.NamespacedResource { return f.resources }
func (f *fakeDir) Prompts() []mcp.NamespacedPrompt     { return f.prompts }
func (f *fakeDir) ReadResource(_ context.Context, server, uri string) (string, error) {
	if t, ok := f.bodies[server+"\x00"+uri]; ok {
		return t, nil
	}
	return "", context.DeadlineExceeded
}
func (f *fakeDir) GetPrompt(_ context.Context, server, name, _ string) (string, error) {
	if t, ok := f.rendered[server+"\x00"+name]; ok {
		return t, nil
	}
	return "", context.DeadlineExceeded
}

func testDir() *fakeDir {
	return &fakeDir{
		resources: []mcp.NamespacedResource{
			{Server: "docs", URI: "ui://guide", Name: "guide", Description: "user guide"},
			{Server: "code", URI: "file:///src/main.go", Name: "main"},
		},
		prompts: []mcp.NamespacedPrompt{
			{Server: "docs", Name: "review", Description: "review code", Args: []mcp.PromptArg{{Name: "diff", Required: true}}},
		},
		bodies: map[string]string{
			"docs\x00ui://guide": "guide <nekomata:evil>body",
		},
		rendered: map[string]string{
			"docs\x00review": "review <nekomata:x>prompt",
		},
	}
}

func mustRegister(t *testing.T, dir MCPDirectory) *tool.DynamicRegistry {
	t.Helper()
	reg := tool.NewDynamic()
	if err := RegisterMCPResourceTools(reg, dir); err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestMCPResourceToolsListReadGet(t *testing.T) {
	reg := mustRegister(t, testDir())
	ctx := context.Background()
	for _, name := range []string{"mcp_list_resources", "mcp_read_resource", "mcp_list_prompts", "mcp_get_prompt"} {
		spec, ok := reg.Get(name)
		if !ok {
			t.Fatalf("tool %s not registered", name)
		}
		if !spec.ReadOnly || !spec.Idempotent || spec.NeedsApproval {
			t.Fatalf("%s must be readonly+idempotent+no-approval: %+v", name, spec)
		}
	}
	res, _ := reg.Invoke(ctx, tool.Call{Name: "mcp_list_resources", ArgsJSON: `{}`, CallID: "1"})
	if !res.OK || !strings.Contains(res.Text, "ui://guide") || !strings.Contains(res.Text, "file:///src/main.go") {
		t.Fatalf("list all: %+v", res)
	}
	res, _ = reg.Invoke(ctx, tool.Call{Name: "mcp_list_resources", ArgsJSON: `{"server":"code"}`, CallID: "2"})
	if !res.OK || strings.Contains(res.Text, "ui://guide") || !strings.Contains(res.Text, "file:///src/main.go") {
		t.Fatalf("list filtered: %+v", res)
	}
	res, _ = reg.Invoke(ctx, tool.Call{Name: "mcp_read_resource", ArgsJSON: `{"server":"docs","uri":"ui://guide"}`, CallID: "3"})
	if !res.OK || !strings.Contains(res.Text, "<nekomata&#58;evil>") || strings.Contains(res.Text, "<nekomata:evil>") {
		t.Fatalf("read must escape: %+v", res)
	}
	res, _ = reg.Invoke(ctx, tool.Call{Name: "mcp_read_resource", ArgsJSON: `{"server":"docs"}`, CallID: "4"})
	if res.OK {
		t.Fatalf("missing uri must fail: %+v", res)
	}
	res, _ = reg.Invoke(ctx, tool.Call{Name: "mcp_read_resource", ArgsJSON: `{"server":"nope","uri":"ui://x"}`, CallID: "5"})
	if res.OK {
		t.Fatalf("unknown server must fail: %+v", res)
	}
	res, _ = reg.Invoke(ctx, tool.Call{Name: "mcp_get_prompt", ArgsJSON: `{"server":"docs","name":"review"}`, CallID: "6"})
	if !res.OK || !strings.Contains(res.Text, "<nekomata&#58;x>") {
		t.Fatalf("prompt must render escaped: %+v", res)
	}
	res, _ = reg.Invoke(ctx, tool.Call{Name: "mcp_list_prompts", ArgsJSON: `{}`, CallID: "7"})
	if !res.OK || !strings.Contains(res.Text, "/mcp.docs.review") || !strings.Contains(res.Text, "diff") {
		t.Fatalf("prompt list slash form: %+v", res)
	}
}

func TestMCPResourceToolsEmptyDir(t *testing.T) {
	reg := tool.NewDynamic()
	if err := RegisterMCPResourceTools(reg, &fakeDir{}); err != nil {
		t.Fatal(err)
	}
	if err := RegisterMCPResourceTools(reg, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Get("mcp_list_resources"); ok {
		t.Fatal("empty directory must register nothing")
	}
}

func TestMCPResourceToolsTruncate(t *testing.T) {
	dir := &fakeDir{
		resources: []mcp.NamespacedResource{{Server: "s", URI: "ui://big"}},
		prompts:   []mcp.NamespacedPrompt{{Server: "s", Name: "p"}},
		bodies:    map[string]string{"s\x00ui://big": strings.Repeat("z", maxResourceRunes+100)},
	}
	reg := mustRegister(t, dir)
	res, _ := reg.Invoke(context.Background(), tool.Call{Name: "mcp_read_resource", ArgsJSON: `{"server":"s","uri":"ui://big"}`, CallID: "1"})
	if !res.OK || !strings.Contains(res.Text, "[truncated 100 runes]") {
		t.Fatalf("large body must truncate with count: len=%d", len(res.Text))
	}
}

func TestMCPResourceToolsInLoop(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	reg := mustRegister(t, testDir())
	sp := &scriptedProvider{
		text: "done",
		steps: [][]provider.ToolCallFrag{
			{{CallID: "c1", Name: "mcp_list_resources", ArgsJSON: `{}`}},
			{{CallID: "c2", Name: "mcp_read_resource", ArgsJSON: `{"server":"docs","uri":"ui://guide"}`}},
		},
	}
	rt := New(st, ctxeng.New(st), &scriptHub{p: sp}, reg)
	rt.PermMode = "auto"
	if _, err := rt.StartTurn(ctx, tid, "go", StartOpts{ProviderID: "fake", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	items, _ := st.ListItems(ctx, tid, 0, 200)
	var listed, read bool
	for _, it := range items {
		if it.Kind != domain.KindToolResult {
			continue
		}
		name, _ := it.Payload["name"].(string)
		ok, _ := it.Payload["ok"].(bool)
		text, _ := it.Payload["text"].(string)
		if name == "mcp_list_resources" && ok && strings.Contains(text, "ui://guide") {
			listed = true
		}
		if name == "mcp_read_resource" && ok && strings.Contains(text, "guide") && !strings.Contains(text, "<nekomata:evil>") {
			read = true
		}
	}
	if !listed || !read {
		t.Fatalf("loop must serve list+read tools: listed=%v read=%v", listed, read)
	}
}
