package provider

import (
	"context"
	"strings"
	"testing"
)

func TestAnthropicStreamTextAndTool(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"type":"message_start","message":{"usage":{"input_tokens":12}}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text"}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hel"}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"lo"}}`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tu1","name":"read"}}`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"a\"}"}}`,
		`data: {"type":"content_block_stop","index":1}`,
		`data: {"type":"message_delta","usage":{"output_tokens":7}}`,
		`data: {"type":"message_stop"}`,
	}, "\n") + "\n"
	a := NewAnthropic(Config{APIKey: "k", Model: "m"})
	a.Doer = stubDoer{status: 200, body: sse}
	ch, err := a.Stream(context.Background(), ModelRequest{
		System: "s", Messages: []WireMsg{{Role: "user", Text: "hi"}},
		Tools: []ToolDef{{Name: "read", Description: "d", SchemaJSON: `{"type":"object"}`}},
	})
	if err != nil {
		t.Fatal(err)
	}
	text, tools, usage := "", 0, (*Usage)(nil)
	for ev := range ch {
		switch ev.Kind {
		case "text_delta":
			text += ev.Text
		case "tool_call_done":
			tools++
			if ev.ToolCall.ArgsJSON != `{"path":"a"}` || ev.ToolCall.Name != "read" {
				t.Fatalf("tool: %+v", ev.ToolCall)
			}
		case "usage":
			usage = ev.Usage
		case "error":
			t.Fatal(ev.Err)
		}
	}
	if text != "hello" || tools != 1 || usage == nil || usage.InTok != 12 || usage.OutTok != 7 {
		t.Fatalf("text=%q tools=%d usage=%+v", text, tools, usage)
	}
}

func TestAnthropicRequestShape(t *testing.T) {
	a := NewAnthropic(Config{Model: "claude"})
	body := a.toRequest(ModelRequest{
		System: "sys",
		Messages: []WireMsg{
			{Role: "user", Text: "hi"},
			{Role: "assistant", ToolCalls: []ToolCallFrag{{CallID: "c1", Name: "read", ArgsJSON: `{"path":"x"}`}}},
			{Role: "tool", ToolResult: &ToolResultWire{CallID: "c1", Name: "read", OK: true, Text: "ok"}},
		},
	})
	msgs := body["messages"].([]map[string]any)
	if len(msgs) != 3 {
		t.Fatalf("messages: %+v", msgs)
	}
	if msgs[1]["role"] != "assistant" || msgs[2]["role"] != "user" {
		t.Fatalf("role mapping: %+v", msgs)
	}
}

func TestGeminiStreamText(t *testing.T) {
	sse := `data: {"candidates":[{"content":{"parts":[{"text":"hi "},{"text":"there"}]}}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}}` + "\n"
	g := NewGemini(Config{APIKey: "k", Model: "gemini-x"})
	g.Doer = stubDoer{status: 200, body: sse}
	ch, err := g.Stream(context.Background(), ModelRequest{Messages: []WireMsg{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	text := ""
	var usage *Usage
	for ev := range ch {
		switch ev.Kind {
		case "text_delta":
			text += ev.Text
		case "usage":
			usage = ev.Usage
		case "error":
			t.Fatal(ev.Err)
		}
	}
	if text != "hi there" || usage == nil || usage.InTok != 3 {
		t.Fatalf("text=%q usage=%+v", text, usage)
	}
}

func TestOpenAIResponsesStream(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"type":"response.output_text.delta","delta":"he"}`,
		`data: {"type":"response.output_text.delta","delta":"y"}`,
		`data: {"type":"response.output_item.done","item":{"type":"function_call","id":"fc_1","call_id":"c1","name":"read","arguments":"{}"}}`,
		`data: {"type":"response.completed","response":{"usage":{"input_tokens":5,"output_tokens":4}}}`,
	}, "\n") + "\n"
	r := NewOpenAIResponses(Config{APIKey: "k", Model: "m"})
	r.Doer = stubDoer{status: 200, body: sse}
	ch, err := r.Stream(context.Background(), ModelRequest{Messages: []WireMsg{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	text, tools := "", 0
	var usage *Usage
	for ev := range ch {
		switch ev.Kind {
		case "text_delta":
			text += ev.Text
		case "tool_call_done":
			tools++
		case "usage":
			usage = ev.Usage
		}
	}
	if text != "hey" || tools != 1 || usage == nil || usage.InTok != 5 {
		t.Fatalf("text=%q tools=%d usage=%+v", text, tools, usage)
	}
}

func TestApplyOpsRFC6902(t *testing.T) {
	doc := map[string]any{"a": []any{1, 2, 3}, "b": map[string]any{"c": 1}}
	out := ApplyOps(doc, []BodyOp{
		{Op: "add", Path: "/a/1", Value: 9},
		{Op: "replace", Path: "/b/c", Value: 2},
		{Op: "remove", Path: "/b/c"},
	})
	arr := out["a"].([]any)
	if len(arr) != 4 || arr[1] != 9 {
		t.Fatalf("add: %+v", arr)
	}
	if _, ok := out["b"].(map[string]any)["c"]; ok {
		t.Fatalf("remove failed: %+v", out["b"])
	}
}

func TestNewDispatchesByAPIType(t *testing.T) {
	for _, typ := range []string{"", "openai-chat", "anthropic", "gemini", "openai-responses", "compat"} {
		p, err := New(Config{APIType: typ, Model: "m"})
		if err != nil || p == nil {
			t.Fatalf("%q: %v", typ, err)
		}
	}
	if _, err := New(Config{APIType: "nope"}); err == nil {
		t.Fatal("unknown api type accepted")
	}
}
