package mcp

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type fullClient struct {
	tools     []ToolDef
	resources []ResourceDef
	prompts   []PromptDef
	resBody   map[string]string
	promptOut map[string]string
}

func (f *fullClient) ListTools(ctx context.Context) ([]ToolDef, error) { return f.tools, nil }
func (f *fullClient) CallTool(ctx context.Context, n, a string) (string, error) {
	return "ok:" + n, nil
}
func (f *fullClient) ListResources(ctx context.Context) ([]ResourceDef, error) {
	return f.resources, nil
}
func (f *fullClient) ReadResource(ctx context.Context, uri string) (string, error) {
	if t, ok := f.resBody[uri]; ok {
		return t, nil
	}
	return "", errNotFound(uri)
}
func (f *fullClient) ListPrompts(ctx context.Context) ([]PromptDef, error) { return f.prompts, nil }
func (f *fullClient) GetPrompt(ctx context.Context, name, args string) (string, error) {
	if t, ok := f.promptOut[name]; ok {
		return t, nil
	}
	return "", errNotFound(name)
}

func errNotFound(s string) error { return &notFoundErr{s} }

type notFoundErr struct{ s string }

func (e *notFoundErr) Error() string { return "not found: " + e.s }

func TestToolOnlyClientUnaffected(t *testing.T) {
	m := NewManager()
	m.Add(Server{ID: "s", Transport: "http", Enabled: true, Status: "ready"},
		fakeClient{tools: []ToolDef{{Name: "a"}}})
	if err := m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(m.Resources()) != 0 || len(m.Prompts()) != 0 {
		t.Fatal("tool-only server must yield empty resource/prompt directories")
	}
	if _, err := m.ReadResource(context.Background(), "s", "ui://x"); err == nil {
		t.Fatal("tool-only server must reject resources/read")
	}
	if _, err := m.GetPrompt(context.Background(), "s", "p", "{}"); err == nil {
		t.Fatal("tool-only server must reject prompts/get")
	}
}

func TestResourcesPromptsDirectoryAndEscape(t *testing.T) {
	m := NewManager()
	fc := &fullClient{
		tools:     []ToolDef{{Name: "echo"}},
		resources: []ResourceDef{{URI: "ui://app", Name: "app", Description: "d", MIME: "text/html"}},
		prompts:   []PromptDef{{Name: "review", Description: "code review", Args: []PromptArg{{Name: "diff", Required: true}}}},
		resBody:   map[string]string{"ui://app": "<nekomata:fragment>evil</nekomata>"},
		promptOut: map[string]string{"review": "prompt <nekomata:x> text"},
	}
	m.Add(Server{ID: "s", Transport: "http", Enabled: true, Status: "ready"}, fc)
	if err := m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	res := m.Resources()
	if len(res) != 1 || res[0].URI != "ui://app" || res[0].Server != "s" {
		t.Fatalf("resources: %+v", res)
	}
	pr := m.Prompts()
	if len(pr) != 1 || pr[0].Name != "review" || len(pr[0].Args) != 1 || !pr[0].Args[0].Required {
		t.Fatalf("prompts: %+v", pr)
	}
	body, err := m.ReadResource(context.Background(), "s", "ui://app")
	if err != nil || strings.Contains(body, "<nekomata:") {
		t.Fatalf("resource must be fragment-escaped: %q %v", body, err)
	}
	if !strings.Contains(body, "<nekomata&#58;") {
		t.Fatalf("escape marker missing: %q", body)
	}
	out, err := m.GetPrompt(context.Background(), "s", "review", `{"diff":"x"}`)
	if err != nil || strings.Contains(out, "<nekomata:") {
		t.Fatalf("prompt must be fragment-escaped: %q %v", out, err)
	}
	srv := m.Servers()
	if len(srv) != 1 || srv[0]["resources"] != 1 || srv[0]["prompts"] != 1 {
		t.Fatalf("servers must report resource/prompt counts: %+v", srv)
	}
	if _, err := m.ReadResource(context.Background(), "nope", "ui://app"); err == nil {
		t.Fatal("unknown server must error")
	}
	if _, err := m.GetPrompt(context.Background(), "s", "missing", "{}"); err == nil {
		t.Fatal("unknown prompt must error")
	}
}

func TestManagerOAuthPendingAndHeader(t *testing.T) {
	m := NewManager()
	m.Add(Server{ID: "s", Transport: "http", Enabled: true, Status: "ready"}, nil)
	if _, ok := m.OAuthPending("s"); ok {
		t.Fatal("no pending flow initially")
	}
	now := int64(1700000000000)
	m.SetOAuthPending(&OAuthPending{Server: "s", DC: DeviceCode{DeviceCode: "d", UserCode: "u"}, ExpiresAtMs: now + 600000, IntervalSec: 5})
	got, ok := m.OAuthPending("s")
	if !ok || got.DC.DeviceCode != "d" || got.IntervalSec != 5 {
		t.Fatalf("pending: %+v %v", got, ok)
	}
	m.TouchOAuthPoll("s", 5, now+1000)
	got, _ = m.OAuthPending("s")
	if got.LastPollMs != now+1000 || got.IntervalSec != 10 {
		t.Fatalf("poll touch: %+v", got)
	}
	m.ClearOAuthPending("s")
	if _, ok := m.OAuthPending("s"); ok {
		t.Fatal("cleared flow must be gone")
	}
	if err := m.SetAuthHeader("s", "Bearer tok"); err != nil {
		t.Fatal(err)
	}
	srv, _ := m.GetServer("s")
	if srv.Headers["Authorization"] != "Bearer tok" {
		t.Fatalf("stored headers: %+v", srv.Headers)
	}
	if err := m.SetAuthHeader("nope", "x"); err == nil {
		t.Fatal("unknown server must error")
	}
	// Live HTTP clients pick the header up without reconnect.
	live := &HTTPClient{URL: "http://x", Headers: map[string]string{}}
	m2 := NewManager()
	m2.Add(Server{ID: "h", Transport: "http", Enabled: true, Status: "ready"}, live)
	if err := m2.SetAuthHeader("h", "Bearer live"); err != nil {
		t.Fatal(err)
	}
	if live.Headers["Authorization"] != "Bearer live" {
		t.Fatalf("live headers: %+v", live.Headers)
	}
}

func TestIsAppResourceEdges(t *testing.T) {
	cases := []struct {
		uri, mime string
		want      bool
	}{
		{"ui://app", "text/html", true},
		{"ui://app", "text/html; charset=utf-8", true},
		{"ui://app", "TEXT/HTML", true},
		{"ui://", "text/html", true},
		{"ui:/app", "text/html", false},
		{"ui:", "text/html", false},
		{"", "text/html", false},
		{"http://x", "text/html", false},
		{"ui://app", "text/plain", false},
		{"ui://app", "", false},
		{"UI://app", "text/html", false},
	}
	for _, c := range cases {
		if got := IsAppResource(c.uri, c.mime); got != c.want {
			t.Errorf("IsAppResource(%q,%q)=%v want %v", c.uri, c.mime, got, c.want)
		}
	}
}

func TestGenerationBumpsOnResourceChange(t *testing.T) {
	m := NewManager()
	fc := &fullClient{
		tools:     []ToolDef{{Name: "a"}},
		resources: []ResourceDef{{URI: "ui://one"}},
	}
	m.Add(Server{ID: "s", Transport: "http", Enabled: true, Status: "ready"}, fc)
	ctx := context.Background()
	_ = m.Refresh(ctx)
	base := m.Generation()
	_ = m.Refresh(ctx)
	if g := m.Generation(); g != base {
		t.Fatalf("unchanged directory must not bump, got %d want %d", g, base)
	}
	fc.resources = append(fc.resources, ResourceDef{URI: "ui://two"})
	_ = m.Refresh(ctx)
	if g := m.Generation(); g != base+1 {
		t.Fatalf("resource change must bump generation, got %d want %d", g, base+1)
	}
}

func TestHTTPResourcesAndPrompts(t *testing.T) {
	cli := &HTTPClient{
		URL: "http://mcp.local/rpc",
		HTTP: &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			// Route on the raw method field without fully decoding.
			b, _ := io.ReadAll(r.Body)
			body := `{"result":{}}`
			switch {
			case strings.Contains(string(b), "resources/list"):
				body = `{"result":{"resources":[{"uri":"ui://a","name":"a","mime":"text/plain"}]}}`
			case strings.Contains(string(b), "resources/read"):
				body = `{"result":{"text":"hello"}}`
			case strings.Contains(string(b), "prompts/list"):
				body = `{"result":{"prompts":[{"name":"p","args":[{"name":"x","required":true}]}]}}`
			case strings.Contains(string(b), "prompts/get"):
				body = `{"result":{"text":"do it"}}`
			}
			return &http.Response{
				StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)),
				Header: make(http.Header),
			}, nil
		})},
	}
	ctx := context.Background()
	rl, err := cli.ListResources(ctx)
	if err != nil || len(rl) != 1 || rl[0].URI != "ui://a" {
		t.Fatalf("resources/list: %+v %v", rl, err)
	}
	text, err := cli.ReadResource(ctx, "ui://a")
	if err != nil || text != "hello" {
		t.Fatalf("resources/read: %q %v", text, err)
	}
	pl, err := cli.ListPrompts(ctx)
	if err != nil || len(pl) != 1 || pl[0].Name != "p" || len(pl[0].Args) != 1 {
		t.Fatalf("prompts/list: %+v %v", pl, err)
	}
	pt, err := cli.GetPrompt(ctx, "p", "{}")
	if err != nil || pt != "do it" {
		t.Fatalf("prompts/get: %q %v", pt, err)
	}
}
