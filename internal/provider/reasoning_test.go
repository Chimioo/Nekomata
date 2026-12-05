package provider

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestOpenAIChatReasoningStreamFieldsAndDedup(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"reasoning_content":"step 1. ","reasoning":"step 1. "}}]}`,
		`data: {"choices":[{"delta":{"reasoning":"step 2."}}]}`,
		`data: {"choices":[{"delta":{"content":"Final answer."}}]}`,
		`data: {"choices":[],"usage":{"prompt_tokens":100,"completion_tokens":45,"prompt_tokens_details":{"cached_tokens":20},"completion_tokens_details":{"reasoning_tokens":30}}}`,
		`data: [DONE]`,
	}, "\n") + "\n"

	o := &OpenAIChat{BaseURL: "http://x", Model: "deepseek-reasoner", Doer: stubDoer{status: 200, body: sse}}
	ch, err := o.Stream(context.Background(), ModelRequest{Messages: []WireMsg{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	var reasoning, text string
	var usage *Usage
	for ev := range ch {
		switch ev.Kind {
		case "reasoning_delta":
			reasoning += ev.Reasoning
		case "text_delta":
			text += ev.Text
		case "usage":
			usage = ev.Usage
		case "error":
			t.Fatal(ev.Err)
		}
	}
	if reasoning != "step 1. step 2." {
		t.Fatalf("want deduped reasoning %q, got %q", "step 1. step 2.", reasoning)
	}
	if text != "Final answer." {
		t.Fatalf("want text %q, got %q", "Final answer.", text)
	}
	if usage == nil || usage.InTok != 100 || usage.OutTok != 45 || usage.CacheRead != 20 || usage.ReasoningTok != 30 {
		t.Fatalf("unexpected usage: %+v", usage)
	}
}

func TestOpenAIChatInlineThinkTagSplit(t *testing.T) {
	// Split <think> and </think> across awkward SSE chunk boundaries.
	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"  <thi"}}]}`,
		`data: {"choices":[{"delta":{"content":"nk>\nplan A"}}]}`,
		`data: {"choices":[{"delta":{"content":" -> plan B</th"}}]}`,
		`data: {"choices":[{"delta":{"content":"ink>\n\nHello!"}}]}`,
		`data: [DONE]`,
	}, "\n") + "\n"

	o := &OpenAIChat{BaseURL: "http://x", Model: "qwen3", Doer: stubDoer{status: 200, body: sse}}
	ch, err := o.Stream(context.Background(), ModelRequest{Messages: []WireMsg{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	var reasoning, text string
	for ev := range ch {
		switch ev.Kind {
		case "reasoning_delta":
			reasoning += ev.Reasoning
		case "text_delta":
			text += ev.Text
		}
	}
	if reasoning != "plan A -> plan B" {
		t.Fatalf("unexpected inline reasoning: %q", reasoning)
	}
	if text != "Hello!" {
		t.Fatalf("unexpected answer text: %q", text)
	}
}

func TestOpenAIChatNormalProseMentioningThinkTagNotHijacked(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"Use <think> tags for CoT."}}]}`,
		`data: [DONE]`,
	}, "\n") + "\n"

	o := &OpenAIChat{BaseURL: "http://x", Model: "gpt-4o", Doer: stubDoer{status: 200, body: sse}}
	ch, err := o.Stream(context.Background(), ModelRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var reasoning, text string
	for ev := range ch {
		switch ev.Kind {
		case "reasoning_delta":
			reasoning += ev.Reasoning
		case "text_delta":
			text += ev.Text
		}
	}
	if reasoning != "" {
		t.Fatalf("prose mentioning <think> must not hijack reasoning, got %q", reasoning)
	}
	if text != "Use <think> tags for CoT." {
		t.Fatalf("unexpected text: %q", text)
	}
}

func TestOpenAIChatReasoningRequestAndReplay(t *testing.T) {
	// DeepSeek uses thinking:{type:enabled} and replays reasoning_content on tool_calls.
	ds := NewOpenAIChat(Config{BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat"})
	body := ds.toChatRequest(ModelRequest{
		ReasoningEffort: "high",
		Messages: []WireMsg{
			{Role: "user", Text: "check"},
			{
				Role:      "assistant",
				Reasoning: "let me read main.go",
				ToolCalls: []ToolCallFrag{{CallID: "c1", Name: "read", ArgsJSON: `{"path":"main.go"}`}},
			},
			{Role: "tool", ToolResult: &ToolResultWire{CallID: "c1", Name: "read", OK: true, Text: "ok"}},
		},
	})
	thinking, _ := body["thinking"].(map[string]any)
	if thinking["type"] != "enabled" {
		t.Fatalf("expected deepseek thinking enabled, got %#v", body["thinking"])
	}
	msgs := body["messages"].([]map[string]any)
	if msgs[1]["reasoning_content"] != "let me read main.go" {
		t.Fatalf("expected reasoning_content replay on tool_calls msg, got %#v", msgs[1])
	}
	if maxTok, _ := body["max_tokens"].(int); maxTok < 16384 {
		t.Fatalf("expected high reasoning max_tokens >= 16384, got %v", body["max_tokens"])
	}

	// Standard OpenAI uses reasoning_effort, mapping max -> high.
	oa := NewOpenAIChat(Config{BaseURL: "https://api.openai.com/v1", Model: "o3-mini"})
	oaBody := oa.toChatRequest(ModelRequest{ReasoningEffort: "max"})
	if oaBody["reasoning_effort"] != "high" {
		t.Fatalf("expected reasoning_effort=high, got %#v", oaBody["reasoning_effort"])
	}

	// OpenRouter uses nested reasoning:{effort}.
	or := NewOpenAIChat(Config{BaseURL: "https://openrouter.ai/api/v1", Model: "anthropic/claude-sonnet-4"})
	orBody := or.toChatRequest(ModelRequest{ReasoningEffort: "medium"})
	orReas, _ := orBody["reasoning"].(map[string]any)
	if orReas["effort"] != "medium" {
		t.Fatalf("expected openrouter reasoning.effort=medium, got %#v", orBody["reasoning"])
	}

	// Qwen uses enable_thinking.
	qw := NewOpenAIChat(Config{BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", Model: "qwen3-max"})
	qwBody := qw.toChatRequest(ModelRequest{ReasoningEffort: "low"})
	if qwBody["enable_thinking"] != true {
		t.Fatalf("expected qwen enable_thinking=true, got %#v", qwBody["enable_thinking"])
	}
}

func TestOpenAIResponsesReasoningRequestAndStream(t *testing.T) {
	r := NewOpenAIResponses(Config{Model: "o3"})
	reqBody := r.toRequest(ModelRequest{ReasoningEffort: "high", Messages: []WireMsg{{Role: "user", Text: "hi"}}})
	reas, _ := reqBody["reasoning"].(map[string]any)
	if reas["effort"] != "high" || reas["summary"] != "auto" {
		t.Fatalf("expected reasoning effort+summary, got %#v", reqBody["reasoning"])
	}

	sse := strings.Join([]string{
		`data: {"type":"response.reasoning_summary_part.added"}`,
		`data: {"type":"response.reasoning_summary_text.delta","delta":"Part one"}`,
		`data: {"type":"response.reasoning_summary_part.added"}`,
		`data: {"type":"response.reasoning_summary_text.delta","delta":"Part two"}`,
		`data: {"type":"response.output_text.delta","delta":"Done"}`,
		`data: {"type":"response.completed","response":{"usage":{"input_tokens":10,"output_tokens":20,"output_tokens_details":{"reasoning_tokens":12}}}}`,
	}, "\n") + "\n"
	r.Doer = stubDoer{status: 200, body: sse}
	ch, err := r.Stream(context.Background(), ModelRequest{ReasoningEffort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	var reasoning, text string
	var usage *Usage
	for ev := range ch {
		switch ev.Kind {
		case "reasoning_delta":
			reasoning += ev.Reasoning
		case "text_delta":
			text += ev.Text
		case "usage":
			usage = ev.Usage
		}
	}
	if reasoning != "Part one\n\nPart two" || text != "Done" || usage == nil || usage.ReasoningTok != 12 {
		t.Fatalf("reasoning=%q text=%q usage=%+v", reasoning, text, usage)
	}
}

func TestAnthropicThinkingRequestStreamAndReplay(t *testing.T) {
	a := NewAnthropic(Config{Model: "claude-sonnet-4-20250514"})
	body := a.toRequest(ModelRequest{
		ReasoningEffort: "high",
		Messages: []WireMsg{
			{Role: "user", Text: "solve"},
			{Role: "assistant", Reasoning: "prior thought", ReasoningSignature: "sig123", Text: "step 1"},
			{Role: "user", Text: "continue"},
		},
	})
	th, _ := body["thinking"].(map[string]any)
	if th["type"] != "enabled" || th["budget_tokens"] != 16384 {
		t.Fatalf("unexpected anthropic thinking: %#v", body["thinking"])
	}
	if maxTok, _ := body["max_tokens"].(int); maxTok <= 16384 {
		t.Fatalf("max_tokens must exceed budget_tokens, got %v", body["max_tokens"])
	}
	raw, _ := json.Marshal(body["messages"])
	if !strings.Contains(string(raw), `"type":"thinking"`) || !strings.Contains(string(raw), `"signature":"sig123"`) {
		t.Fatalf("expected signed thinking block replay, got %s", raw)
	}

	sse := strings.Join([]string{
		`data: {"type":"message_start","message":{"usage":{"input_tokens":50}}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking"}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hmm..."}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-abc"}}`,
		`data: {"type":"content_block_stop","index":0}`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"text"}}`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"42"}}`,
		`data: {"type":"content_block_stop","index":1}`,
		`data: {"type":"message_delta","usage":{"output_tokens":20,"output_tokens_details":{"thinking_tokens":14}}}`,
		`data: {"type":"message_stop"}`,
	}, "\n") + "\n"
	a.Doer = stubDoer{status: 200, body: sse}
	ch, err := a.Stream(context.Background(), ModelRequest{ReasoningEffort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	var reasoning, sig, text string
	var usage *Usage
	for ev := range ch {
		switch ev.Kind {
		case "reasoning_delta":
			reasoning += ev.Reasoning
		case "reasoning_signature":
			sig += ev.Signature
		case "text_delta":
			text += ev.Text
		case "usage":
			usage = ev.Usage
		}
	}
	if reasoning != "hmm..." || sig != "sig-abc" || text != "42" || usage == nil || usage.ReasoningTok != 14 {
		t.Fatalf("reasoning=%q sig=%q text=%q usage=%+v", reasoning, sig, text, usage)
	}
}

func TestGeminiThinkingConfigAndThoughtParts(t *testing.T) {
	// Gemini 2.5 uses thinkingBudget + includeThoughts.
	g25 := NewGemini(Config{Model: "gemini-2.5-pro"})
	b25 := g25.toRequest(ModelRequest{ReasoningEffort: "medium"})
	gc25, _ := b25["generationConfig"].(map[string]any)
	tc25, _ := gc25["thinkingConfig"].(map[string]any)
	if tc25["includeThoughts"] != true || tc25["thinkingBudget"] != 8192 {
		t.Fatalf("unexpected gemini 2.5 thinkingConfig: %#v", tc25)
	}

	// Gemini 3/4 uses thinkingLevel + includeThoughts.
	g3 := NewGemini(Config{Model: "gemini-3-pro-preview"})
	b3 := g3.toRequest(ModelRequest{ReasoningEffort: "high"})
	gc3, _ := b3["generationConfig"].(map[string]any)
	tc3, _ := gc3["thinkingConfig"].(map[string]any)
	if tc3["includeThoughts"] != true || tc3["thinkingLevel"] != "HIGH" {
		t.Fatalf("unexpected gemini 3 thinkingConfig: %#v", tc3)
	}

	// Stream separates thought:true into reasoning_delta rather than text_delta.
	sse := strings.Join([]string{
		`data: {"candidates":[{"content":{"parts":[{"text":"analyzing...","thought":true,"thoughtSignature":"gsig1"}]}}]}`,
		`data: {"candidates":[{"content":{"parts":[{"text":"Answer!"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"thoughtsTokenCount":18}}`,
	}, "\n") + "\n"
	g25.Doer = stubDoer{status: 200, body: sse}
	ch, err := g25.Stream(context.Background(), ModelRequest{ReasoningEffort: "medium"})
	if err != nil {
		t.Fatal(err)
	}
	var reasoning, sig, text string
	var usage *Usage
	for ev := range ch {
		switch ev.Kind {
		case "reasoning_delta":
			reasoning += ev.Reasoning
			sig += ev.Signature
		case "text_delta":
			text += ev.Text
		case "usage":
			usage = ev.Usage
		}
	}
	if reasoning != "analyzing..." || sig != "gsig1" || text != "Answer!" {
		t.Fatalf("reasoning=%q sig=%q text=%q", reasoning, sig, text)
	}
	if usage == nil || usage.ReasoningTok != 18 {
		t.Fatalf("unexpected usage: %+v", usage)
	}
}
