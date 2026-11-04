package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestHelperMCPServer acts as a fake MCP server over stdio when re-execed.
func TestHelperMCPServer(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_HELPER") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 1024*1024), maxMsgBytes)
	w := bufio.NewWriter(os.Stdout)
	defer w.Flush()
	for sc.Scan() {
		line := sc.Bytes()
		var req struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}
		var result any = map[string]any{}
		switch req.Method {
		case "initialize":
			result = map[string]any{"ok": true}
		case "tools/list":
			result = map[string]any{"tools": []ToolDef{{Name: "echo", Description: "e"}}}
		case "tools/call":
			var p struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &p)
			result = map[string]any{"text": "called:" + p.Name}
		case "resources/list":
			result = map[string]any{"resources": []ResourceDef{{URI: "ui://app", Name: "app", MIME: "text/html"}}}
		case "resources/read":
			result = map[string]any{"text": "res-body"}
		case "prompts/list":
			result = map[string]any{"prompts": []PromptDef{{Name: "review"}}}
		case "prompts/get":
			result = map[string]any{"text": "prompt-body"}
		}
		rb, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		rb = append(rb, 10)
		w.Write(rb)
		w.Flush()
	}
	os.Exit(0)
}

func startHelper(t *testing.T) *StdioClient {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=TestHelperMCPServer")
	cmd.Env = append(os.Environ(), "GO_WANT_MCP_HELPER=1")
	c, err := AttachStdio(context.Background(), cmd, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestStdioListAndCall(t *testing.T) {
	c := startHelper(t)
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tools, err := c.ListTools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools: %+v", tools)
	}
	out, err := c.CallTool(ctx, "echo", "{}")
	if err != nil || out != "called:echo" {
		t.Fatalf("call: %q %v", out, err)
	}
}

func TestStdioResourcesAndPrompts(t *testing.T) {
	c := startHelper(t)
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rl, err := c.ListResources(ctx)
	if err != nil || len(rl) != 1 || rl[0].URI != "ui://app" {
		t.Fatalf("resources/list: %+v %v", rl, err)
	}
	body, err := c.ReadResource(ctx, "ui://app")
	if err != nil || body != "res-body" {
		t.Fatalf("resources/read: %q %v", body, err)
	}
	pl, err := c.ListPrompts(ctx)
	if err != nil || len(pl) != 1 || pl[0].Name != "review" {
		t.Fatalf("prompts/list: %+v %v", pl, err)
	}
	pt, err := c.GetPrompt(ctx, "review", "{}")
	if err != nil || pt != "prompt-body" {
		t.Fatalf("prompts/get: %q %v", pt, err)
	}
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHTTPListAndCall(t *testing.T) {
	cli := &HTTPClient{
		URL: "http://mcp.local/rpc",
		HTTP: &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			var req struct {
				Method string `json:"method"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			var body string
			switch req.Method {
			case "tools/list":
				body = `{"result":{"tools":[{"name":"w","description":"d"}]}}`
			default:
				body = `{"result":{"text":"http-ok"}}`
			}
			return &http.Response{
				StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)),
				Header: make(http.Header),
			}, nil
		})},
	}
	ctx := context.Background()
	tools, err := cli.ListTools(ctx)
	if err != nil || len(tools) != 1 || tools[0].Name != "w" {
		t.Fatalf("tools: %+v %v", tools, err)
	}
	out, err := cli.CallTool(ctx, "w", "{}")
	if err != nil || out != "http-ok" {
		t.Fatalf("call: %q %v", out, err)
	}
}

func TestGenerationBumpsOnChange(t *testing.T) {
	m := NewManager()
	fc := &switchClient{tools: []ToolDef{{Name: "a"}}}
	m.Add(Server{ID: "s", Transport: "http", Enabled: true, Status: "ready"}, fc)
	ctx := context.Background()
	_ = m.Refresh(ctx)
	if g := m.Generation(); g != 1 {
		t.Fatalf("first load bumps, got %d", g)
	}
	_ = m.Refresh(ctx)
	if g := m.Generation(); g != 1 {
		t.Fatalf("same list must not bump, got %d", g)
	}
	fc.tools = []ToolDef{{Name: "a"}, {Name: "b"}}
	_ = m.Refresh(ctx)
	if g := m.Generation(); g != 2 {
		t.Fatalf("changed list bumps, got %d", g)
	}
}

type switchClient struct{ tools []ToolDef }

func (s *switchClient) ListTools(ctx context.Context) ([]ToolDef, error) { return s.tools, nil }
func (s *switchClient) CallTool(ctx context.Context, n, a string) (string, error) {
	return "ok", nil
}

var _ = fmt.Sprint
