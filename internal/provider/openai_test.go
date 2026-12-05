package provider

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type stubDoer struct {
	status int
	body   string
}

func (s stubDoer) Do(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: s.status,
		Body:       io.NopCloser(strings.NewReader(s.body)),
		Header:     make(http.Header),
	}, nil
}

func TestOpenAITextAndToolStream(t *testing.T) {
	sse := "data: {\"choices\":[{\"delta\":{\"content\":\"hel\"}}]}\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"lo\"}}]}\n" +
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"id\":\"c1\",\"function\":{\"name\":\"read\",\"arguments\":\"{\\\"path\\\":\\\"a\\\"}\"}}]}}]}\n" +
		"data: [DONE]\n"
	o := &OpenAIChat{BaseURL: "http://x", Model: "m", Doer: stubDoer{status: 200, body: sse}}
	ch, err := o.Stream(context.Background(), ModelRequest{System: "s", Messages: []WireMsg{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	text, tools, done := "", 0, false
	for ev := range ch {
		switch ev.Kind {
		case "text_delta":
			text += ev.Text
		case "tool_call_done":
			tools++
			if ev.ToolCall.ArgsJSON != "{\"path\":\"a\"}" {
				t.Fatalf("bad args: %s", ev.ToolCall.ArgsJSON)
			}
		case "done":
			done = true
		case "error":
			t.Fatal(ev.Err)
		}
	}
	if text != "hello" || tools != 1 || !done {
		t.Fatalf("text=%q tools=%d done=%v", text, tools, done)
	}
}

func TestOpenAIErrorKinds(t *testing.T) {
	for status, kind := range map[int]string{401: "auth", 429: "rate_limited", 500: "server_5xx"} {
		o := &OpenAIChat{BaseURL: "http://x", Model: "m", Doer: stubDoer{status: status, body: "nope"}}
		ch, _ := o.Stream(context.Background(), ModelRequest{})
		ev := <-ch
		if ev.Kind != "error" || ev.Err.Kind != kind {
			t.Fatalf("status %d -> %v", status, ev.Err)
		}
	}
}

func TestSystemAsUserCompat(t *testing.T) {
	o := &OpenAIChat{BaseURL: "http://x", Model: "m", Compat: Compat{SystemAsUser: true}}
	body := o.toChatRequest(ModelRequest{System: "sys", Messages: []WireMsg{{Role: "user", Text: "hi"}}})
	msgs := body["messages"].([]map[string]any)
	if msgs[0]["role"] != "user" {
		t.Fatal("system should downgrade to user")
	}
}

// Strict gateways reject explicit null content on assistant tool_calls
// messages and empty arguments strings; the request shape must omit
// content and default arguments to "{}".
func TestToolCallsMessageShape(t *testing.T) {
	o := &OpenAIChat{BaseURL: "http://x", Model: "m"}
	body := o.toChatRequest(ModelRequest{Messages: []WireMsg{
		{Role: "assistant", ToolCalls: []ToolCallFrag{
			{CallID: "c1", Name: "read", ArgsJSON: ""},
			{CallID: "c2", Name: "grep", ArgsJSON: "{\"p\":\"x\"}"},
		}},
	}})
	msgs := body["messages"].([]map[string]any)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}
	m := msgs[0]
	if _, hasContent := m["content"]; hasContent {
		t.Fatalf("tool_calls message must omit content, got %v", m["content"])
	}
	tc := m["tool_calls"].([]map[string]any)
	if len(tc) != 2 {
		t.Fatalf("expected 2 grouped calls, got %d", len(tc))
	}
	fn := tc[0]["function"].(map[string]any)
	if fn["arguments"] != "{}" {
		t.Fatalf("empty arguments must default to {}, got %q", fn["arguments"])
	}
	fn2 := tc[1]["function"].(map[string]any)
	if fn2["arguments"] != "{\"p\":\"x\"}" {
		t.Fatalf("non-empty arguments must pass through, got %q", fn2["arguments"])
	}
}

// Continuation chunks (arguments only, often id-less) must merge into the
// open call instead of splitting off a phantom nameless call.
func TestOpenAIToolCallChunkReassembly(t *testing.T) {
	cases := map[string]string{
		"indexed continuation": "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"function\":{\"name\":\"read\",\"arguments\":\"\"}}]}}]}\n" +
			"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"{\\\"path\\\":\\\"a\\\"}\"}}]}}]}\n" +
			"data: [DONE]\n",
		"bare continuation": "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"id\":\"c1\",\"function\":{\"name\":\"read\",\"arguments\":\"\"}}]}}]}\n" +
			"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"function\":{\"arguments\":\"{\\\"path\\\":\\\"a\\\"}\"}}]}}]}\n" +
			"data: [DONE]\n",
	}
	for name, sse := range cases {
		o := &OpenAIChat{BaseURL: "http://x", Model: "m", Doer: stubDoer{status: 200, body: sse}}
		ch, err := o.Stream(context.Background(), ModelRequest{})
		if err != nil {
			t.Fatal(err)
		}
		var calls []*ToolCallFrag
		for ev := range ch {
			if ev.Kind == "tool_call_done" {
				calls = append(calls, ev.ToolCall)
			}
			if ev.Kind == "error" {
				t.Fatalf("%s: %v", name, ev.Err)
			}
		}
		if len(calls) != 1 {
			t.Fatalf("%s: expected 1 reassembled call, got %d", name, len(calls))
		}
		if calls[0].CallID != "c1" || calls[0].Name != "read" || calls[0].ArgsJSON != "{\"path\":\"a\"}" {
			t.Fatalf("%s: bad reassembly: %+v", name, calls[0])
		}
	}
}
