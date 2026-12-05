package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// OpenAIResponses is the /v1/responses SSE adapter (Plan 08 §1).
type OpenAIResponses struct {
	BaseURL                string
	FullURL                bool
	APIKey                 string
	Model                  string
	Headers                map[string]string
	Query                  map[string]string
	BodyMerge              map[string]any
	BodyOps                []BodyOp
	Doer                   HTTPDoer
	Caps                   ModelCaps
	HasCaps                bool
	PerModel               map[string]ModelCaps
	PerModelReasoningLevel map[string]string
	MaxOutput              int
	AllowPrivateNetwork    bool
}

func NewOpenAIResponses(cfg Config) *OpenAIResponses {
	r := &OpenAIResponses{
		BaseURL: cfg.BaseURL, FullURL: cfg.FullURL, APIKey: cfg.APIKey, Model: cfg.Model,
		Headers: cfg.Headers, Query: cfg.Query, BodyMerge: cfg.BodyMerge, BodyOps: cfg.BodyOps,
		Caps: cfg.Caps, HasCaps: cfg.HasCaps, PerModel: cfg.PerModel,
		PerModelReasoningLevel: cfg.PerModelReasoningLevel, MaxOutput: cfg.MaxOutput,
		AllowPrivateNetwork: cfg.AllowPrivateNetwork,
	}
	if r.BaseURL == "" {
		r.BaseURL = "https://api.openai.com/v1"
	}
	return r
}

func (r *OpenAIResponses) Family() string { return "openai" }

func (r *OpenAIResponses) endpoint() string {
	if r.FullURL {
		return r.BaseURL
	}
	return strings.TrimSuffix(r.BaseURL, "/") + "/responses"
}

func (r *OpenAIResponses) Capabilities(model string) ModelCaps {
	return Config{Caps: r.Caps, HasCaps: r.HasCaps, PerModel: r.PerModel}.CapsFor(
		model, ModelCaps{Context: 128000, MaxOutput: 8192, Vision: true, ToolUse: true, Reasoning: true, Cache: true})
}

func (r *OpenAIResponses) toRequest(req ModelRequest) map[string]any {
	model := requestModel(req.Model, r.Model)
	effort := NormalizeReasoningEffort(req.ReasoningEffort)
	if effort == "" {
		effort = DefaultReasoningFor(r.PerModelReasoningLevel, model)
	}
	maxOut := r.MaxOutput
	if maxOut <= 0 {
		maxOut = r.Capabilities(model).MaxOutput
	}
	if maxOut <= 0 {
		maxOut = 4096
	}
	if effort != "" && effort != "off" {
		minThinkingOut := 8192
		if effort == "high" || effort == "max" {
			minThinkingOut = 16384
		}
		if maxOut < minThinkingOut {
			maxOut = minThinkingOut
		}
	}
	body := map[string]any{"model": model, "stream": true, "max_output_tokens": maxOut}
	if effort != "" && effort != "off" {
		mapped := effort
		if mapped == "max" {
			mapped = "high"
		}
		// Always request summary:"auto" so OpenAI Responses streams visible
		// chain-of-thought summaries via response.reasoning_summary_text.delta.
		body["reasoning"] = map[string]any{
			"effort":  mapped,
			"summary": "auto",
		}
	}
	if req.System != "" {
		body["instructions"] = req.System
	}
	var input []map[string]any
	for _, m := range req.Messages {
		switch {
		case m.ToolResult != nil:
			input = append(input, map[string]any{
				"type": "function_call_output", "call_id": m.ToolResult.CallID, "output": m.ToolResult.Text,
			})
		case len(m.ToolCalls) > 0:
			if m.Text != "" {
				input = append(input, map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": m.Text}}})
			}
			for _, tc := range m.ToolCalls {
				input = append(input, map[string]any{
					"type": "function_call", "call_id": tc.CallID, "name": tc.Name, "arguments": tc.ArgsJSON,
				})
			}
		default:
			role := m.Role
			typ := "input_text"
			if role == "assistant" {
				typ = "output_text"
			}
			if role != "user" && role != "assistant" {
				role = "user"
			}
			if m.Text != "" {
				input = append(input, map[string]any{"role": role, "content": []any{map[string]any{"type": typ, "text": m.Text}}})
			}
		}
	}
	body["input"] = input
	if len(req.Tools) > 0 {
		var tools []map[string]any
		for _, t := range req.Tools {
			var schema any = map[string]any{"type": "object"}
			_ = json.Unmarshal([]byte(t.SchemaJSON), &schema)
			tools = append(tools, map[string]any{"type": "function", "name": t.Name, "description": t.Description, "parameters": schema})
		}
		body["tools"] = tools
	}
	return body
}

func (r *OpenAIResponses) Stream(ctx context.Context, req ModelRequest) (<-chan StreamEvent, error) {
	if r.Doer == nil {
		if err := guardEndpointWith(ctx, r.endpoint(), r.AllowPrivateNetwork); err != nil {
			ch := make(chan StreamEvent, 1)
			ch <- StreamEvent{Kind: "error", Err: &ProviderErr{Kind: "network", Message: err.Error()}}
			close(ch)
			return ch, nil
		}
	}
	payload := r.toRequest(req)
	if len(r.BodyMerge) > 0 {
		payload = MergeBody(payload, r.BodyMerge)
	}
	payload = ApplyOps(payload, r.BodyOps)
	raw, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, "POST", r.endpoint(), bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	for k, v := range r.Headers {
		httpReq.Header.Set(k, v)
	}
	if r.APIKey != "" && httpReq.Header.Get("Authorization") == "" {
		httpReq.Header.Set("Authorization", "Bearer "+r.APIKey)
	}
	// Relay routing: gateways such as the OpenCode Go relay require a stable
	// per-conversation session header. Explicit config headers win; otherwise
	// fall back to the ctxeng session id (the thread id).
	if httpReq.Header.Get("x-opencode-session") == "" {
		if sid, _ := req.Meta["session_id"].(string); sid != "" {
			httpReq.Header.Set("x-opencode-session", sid)
		}
	}
	if len(r.Query) > 0 {
		q := httpReq.URL.Query()
		for k, v := range r.Query {
			q.Set(k, v)
		}
		httpReq.URL.RawQuery = q.Encode()
	}
	doer := r.Doer
	if doer == nil {
		doer = http.DefaultClient
	}
	resp, err := doer.Do(httpReq)
	if err != nil {
		return oneEvent(StreamEvent{Kind: "error", Err: &ProviderErr{Kind: "network", Message: err.Error()}}), nil
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		return oneEvent(StreamEvent{Kind: "error", Err: classifyHTTP(resp.StatusCode, string(b))}), nil
	}
	ch := make(chan StreamEvent, 64)
	go func() {
		defer close(ch)
		defer resp.Body.Close()
		seq := int64(0)
		args := map[string]*strings.Builder{}
		var usage *Usage
		hadReasoningPart := false
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 1024*1024), 4*1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "" || data == "[DONE]" {
				continue
			}
			var ev struct {
				Type   string `json:"type"`
				Delta  string `json:"delta"`
				ItemID string `json:"item_id"`
				Name   string `json:"name"`
				Item   struct {
					Type      string `json:"type"`
					ID        string `json:"id"`
					CallID    string `json:"call_id"`
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"item"`
				Response struct {
					Usage struct {
						InputTokens  int64 `json:"input_tokens"`
						OutputTokens int64 `json:"output_tokens"`
						InputDetails struct {
							CachedTokens int64 `json:"cached_tokens"`
						} `json:"input_tokens_details"`
						OutputDetails struct {
							ReasoningTokens int64 `json:"reasoning_tokens"`
						} `json:"output_tokens_details"`
					} `json:"usage"`
				} `json:"response"`
				Error struct {
					Message string `json:"message"`
					Code    string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(data), &ev); err != nil {
				continue
			}
			switch ev.Type {
			case "response.output_text.delta":
				seq++
				ch <- StreamEvent{Kind: "text_delta", SeqInTurn: seq, Text: ev.Delta}
			case "response.reasoning_summary_part.added":
				if hadReasoningPart {
					seq++
					ch <- StreamEvent{Kind: "reasoning_delta", SeqInTurn: seq, Reasoning: "\n\n"}
				}
				hadReasoningPart = true
			case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
				hadReasoningPart = true
				seq++
				ch <- StreamEvent{Kind: "reasoning_delta", SeqInTurn: seq, Reasoning: ev.Delta}
			case "response.function_call_arguments.delta":
				if args[ev.ItemID] == nil {
					args[ev.ItemID] = &strings.Builder{}
				}
				args[ev.ItemID].WriteString(ev.Delta)
			case "response.output_item.done":
				if ev.Item.Type == "function_call" {
					id := strings.TrimPrefix(ev.Item.ID, "fc_")
					if id == "" {
						id = ev.Item.CallID
					}
					seq++
					ch <- StreamEvent{Kind: "tool_call_done", SeqInTurn: seq, CallID: id,
						ToolCall: &ToolCallFrag{CallID: id, Name: ev.Item.Name, ArgsJSON: ev.Item.Arguments}}
				}
			case "response.completed":
				u := ev.Response.Usage
				usage = &Usage{InTok: u.InputTokens, OutTok: u.OutputTokens, CacheRead: u.InputDetails.CachedTokens, ReasoningTok: u.OutputDetails.ReasoningTokens}
			case "error":
				ch <- StreamEvent{Kind: "error", Err: &ProviderErr{Kind: "server_5xx", Message: ev.Error.Message}}
				return
			}
		}
		if usage != nil {
			ch <- StreamEvent{Kind: "usage", SeqInTurn: seq, Usage: usage}
		}
		seq++
		ch <- StreamEvent{Kind: "done", SeqInTurn: seq}
	}()
	return ch, nil
}
