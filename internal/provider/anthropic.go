package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Anthropic is the Messages API SSE adapter (Plan 08 §1).
type Anthropic struct {
	BaseURL                string
	FullURL                bool
	APIKey                 string
	Model                  string
	Version                string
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

func NewAnthropic(cfg Config) *Anthropic {
	a := &Anthropic{
		BaseURL: cfg.BaseURL, FullURL: cfg.FullURL, APIKey: cfg.APIKey, Model: cfg.Model,
		Headers: cfg.Headers, Query: cfg.Query, BodyMerge: cfg.BodyMerge, BodyOps: cfg.BodyOps,
		Caps: cfg.Caps, HasCaps: cfg.HasCaps, PerModel: cfg.PerModel,
		PerModelReasoningLevel: cfg.PerModelReasoningLevel, MaxOutput: cfg.MaxOutput,
		AllowPrivateNetwork: cfg.AllowPrivateNetwork,
		Version:             "2023-06-01",
	}
	if a.BaseURL == "" {
		a.BaseURL = "https://api.anthropic.com"
	}
	return a
}

func (a *Anthropic) Family() string { return "anthropic" }

func (a *Anthropic) endpoint() string {
	if a.FullURL {
		return a.BaseURL
	}
	return strings.TrimSuffix(a.BaseURL, "/") + "/v1/messages"
}

func (a *Anthropic) Capabilities(model string) ModelCaps {
	return Config{Caps: a.Caps, HasCaps: a.HasCaps, PerModel: a.PerModel}.CapsFor(
		model, ModelCaps{Context: 200000, MaxOutput: 8192, Vision: true, ToolUse: true, Reasoning: true, Cache: true})
}

func (a *Anthropic) toRequest(req ModelRequest) map[string]any {
	model := requestModel(req.Model, a.Model)
	effort := NormalizeReasoningEffort(req.ReasoningEffort)
	if effort == "" {
		effort = DefaultReasoningFor(a.PerModelReasoningLevel, model)
	}
	maxOut := a.MaxOutput
	if maxOut <= 0 {
		maxOut = a.Capabilities(model).MaxOutput
	}
	if maxOut <= 0 {
		maxOut = 4096
	}
	var thinkingBudget int
	switch effort {
	case "low":
		thinkingBudget = 2048
	case "medium":
		thinkingBudget = 8192
	case "high":
		thinkingBudget = 16384
	case "max":
		thinkingBudget = 32768
	}
	if thinkingBudget > 0 {
		// Anthropic requires max_tokens > thinking.budget_tokens with room for answer tokens.
		if minMax := thinkingBudget + 4096; maxOut < minMax {
			maxOut = minMax
		}
	}
	body := map[string]any{"model": model, "max_tokens": maxOut, "stream": true}
	if thinkingBudget > 0 {
		body["thinking"] = map[string]any{
			"type":          "enabled",
			"budget_tokens": thinkingBudget,
		}
	}
	if req.System != "" {
		body["system"] = req.System
	}
	var msgs []map[string]any
	appendMsg := func(role string, block map[string]any) {
		if len(msgs) > 0 && msgs[len(msgs)-1]["role"] == role {
			content := msgs[len(msgs)-1]["content"].([]any)
			msgs[len(msgs)-1]["content"] = append(content, block)
			return
		}
		msgs = append(msgs, map[string]any{"role": role, "content": []any{block}})
	}
	for _, m := range req.Messages {
		switch {
		case m.ToolResult != nil:
			tr := map[string]any{"type": "tool_result", "tool_use_id": m.ToolResult.CallID, "content": m.ToolResult.Text}
			if !m.ToolResult.OK {
				tr["is_error"] = true
			}
			appendMsg("user", tr)
		case len(m.ToolCalls) > 0:
			if m.Reasoning != "" && m.ReasoningSignature != "" {
				appendMsg("assistant", map[string]any{
					"type":      "thinking",
					"thinking":  m.Reasoning,
					"signature": m.ReasoningSignature,
				})
			}
			if m.Text != "" {
				appendMsg("assistant", map[string]any{"type": "text", "text": m.Text})
			}
			for _, tc := range m.ToolCalls {
				var input any = map[string]any{}
				if tc.ArgsJSON != "" {
					if err := json.Unmarshal([]byte(tc.ArgsJSON), &input); err != nil {
						input = map[string]any{"_raw": tc.ArgsJSON}
					}
				}
				appendMsg("assistant", map[string]any{"type": "tool_use", "id": tc.CallID, "name": tc.Name, "input": input})
			}
		default:
			role := m.Role
			if role == "tool" {
				role = "user"
			}
			if role != "assistant" {
				role = "user"
			}
			if role == "assistant" && m.Reasoning != "" && m.ReasoningSignature != "" {
				appendMsg("assistant", map[string]any{
					"type":      "thinking",
					"thinking":  m.Reasoning,
					"signature": m.ReasoningSignature,
				})
			}
			if m.Text != "" {
				appendMsg(role, map[string]any{"type": "text", "text": m.Text})
			}
		}
	}
	body["messages"] = msgs
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			var schema any = map[string]any{"type": "object"}
			_ = json.Unmarshal([]byte(t.SchemaJSON), &schema)
			tools = append(tools, map[string]any{"name": t.Name, "description": t.Description, "input_schema": schema})
		}
		body["tools"] = tools
	}
	for _, idx := range req.CacheBreakpoints {
		_ = idx // Anthropic cache_control is applied per content block; kept in Meta for now
	}
	return body
}

func (a *Anthropic) Stream(ctx context.Context, req ModelRequest) (<-chan StreamEvent, error) {
	if a.Doer == nil {
		if err := guardEndpointWith(ctx, a.endpoint(), a.AllowPrivateNetwork); err != nil {
			ch := make(chan StreamEvent, 1)
			ch <- StreamEvent{Kind: "error", Err: &ProviderErr{Kind: "network", Message: err.Error()}}
			close(ch)
			return ch, nil
		}
	}
	payload := a.toRequest(req)
	if len(a.BodyMerge) > 0 {
		payload = MergeBody(payload, a.BodyMerge)
	}
	payload = ApplyOps(payload, a.BodyOps)
	raw, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, "POST", a.endpoint(), bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("anthropic-version", a.Version)
	for k, v := range a.Headers {
		httpReq.Header.Set(k, v)
	}
	if a.APIKey != "" && httpReq.Header.Get("x-api-key") == "" {
		httpReq.Header.Set("x-api-key", a.APIKey)
	}
	if len(a.Query) > 0 {
		q := httpReq.URL.Query()
		for k, v := range a.Query {
			q.Set(k, v)
		}
		httpReq.URL.RawQuery = q.Encode()
	}
	doer := a.Doer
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
		return oneEvent(StreamEvent{Kind: "error", Err: classifyAnthropic(resp.StatusCode, string(b))}), nil
	}
	ch := make(chan StreamEvent, 64)
	go func() {
		defer close(ch)
		defer resp.Body.Close()
		seq := int64(0)
		type blockState struct {
			kind string
			id   string
			name string
			args strings.Builder
		}
		blocks := map[int]*blockState{}
		var usage *Usage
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
				Type    string `json:"type"`
				Index   int    `json:"index"`
				Message struct {
					Usage struct {
						InputTokens  int64 `json:"input_tokens"`
						OutputTokens int64 `json:"output_tokens"`
					} `json:"usage"`
				} `json:"message"`
				ContentBlock struct {
					Type      string `json:"type"`
					ID        string `json:"id"`
					Name      string `json:"name"`
					Thinking  string `json:"thinking"`
					Signature string `json:"signature"`
					Data      string `json:"data"`
				} `json:"content_block"`
				Delta struct {
					Type        string `json:"type"`
					Text        string `json:"text"`
					Thinking    string `json:"thinking"`
					Signature   string `json:"signature"`
					PartialJSON string `json:"partial_json"`
					StopReason  string `json:"stop_reason"`
				} `json:"delta"`
				Usage struct {
					InputTokens              int64 `json:"input_tokens"`
					OutputTokens             int64 `json:"output_tokens"`
					CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
					CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
					OutputTokensDetails      struct {
						ThinkingTokens int64 `json:"thinking_tokens"`
					} `json:"output_tokens_details"`
				} `json:"usage"`
				Error struct {
					Type    string `json:"type"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(data), &ev); err != nil {
				continue
			}
			switch ev.Type {
			case "message_start":
				usage = &Usage{InTok: ev.Message.Usage.InputTokens, OutTok: ev.Message.Usage.OutputTokens}
			case "content_block_start":
				blocks[ev.Index] = &blockState{kind: ev.ContentBlock.Type, id: ev.ContentBlock.ID, name: ev.ContentBlock.Name}
				if ev.ContentBlock.Type == "thinking" {
					if ev.ContentBlock.Thinking != "" {
						seq++
						ch <- StreamEvent{Kind: "reasoning_delta", SeqInTurn: seq, Reasoning: ev.ContentBlock.Thinking, Signature: ev.ContentBlock.Signature}
					} else if ev.ContentBlock.Signature != "" {
						seq++
						ch <- StreamEvent{Kind: "reasoning_signature", SeqInTurn: seq, Signature: ev.ContentBlock.Signature}
					}
				} else if ev.ContentBlock.Type == "redacted_thinking" {
					seq++
					ch <- StreamEvent{Kind: "reasoning_delta", SeqInTurn: seq, Reasoning: "[已加密思维过程]", Signature: ev.ContentBlock.Data}
				}
			case "content_block_delta":
				b := blocks[ev.Index]
				if b == nil {
					b = &blockState{}
					blocks[ev.Index] = b
				}
				switch ev.Delta.Type {
				case "text_delta":
					seq++
					ch <- StreamEvent{Kind: "text_delta", SeqInTurn: seq, Text: ev.Delta.Text}
				case "thinking_delta":
					seq++
					ch <- StreamEvent{Kind: "reasoning_delta", SeqInTurn: seq, Reasoning: ev.Delta.Thinking}
				case "signature_delta":
					if ev.Delta.Signature != "" {
						seq++
						ch <- StreamEvent{Kind: "reasoning_signature", SeqInTurn: seq, Signature: ev.Delta.Signature}
					}
				case "input_json_delta":
					b.args.WriteString(ev.Delta.PartialJSON)
				}
			case "content_block_stop":
				b := blocks[ev.Index]
				if b != nil && b.kind == "tool_use" {
					seq++
					ch <- StreamEvent{Kind: "tool_call_done", SeqInTurn: seq, CallID: b.id,
						ToolCall: &ToolCallFrag{CallID: b.id, Name: b.name, ArgsJSON: b.args.String()}}
				}
			case "message_delta":
				if usage == nil {
					usage = &Usage{}
				}
				if ev.Usage.InputTokens > 0 {
					usage.InTok = ev.Usage.InputTokens
				}
				if ev.Usage.OutputTokens > 0 {
					usage.OutTok = ev.Usage.OutputTokens
				}
				usage.CacheRead = ev.Usage.CacheReadInputTokens
				usage.CacheWrite = ev.Usage.CacheCreationInputTokens
				if ev.Usage.OutputTokensDetails.ThinkingTokens > 0 {
					usage.ReasoningTok = ev.Usage.OutputTokensDetails.ThinkingTokens
				}
			case "message_stop":
				if usage != nil {
					ch <- StreamEvent{Kind: "usage", SeqInTurn: seq, Usage: usage}
				}
				seq++
				ch <- StreamEvent{Kind: "done", SeqInTurn: seq}
				return
			case "error":
				ch <- StreamEvent{Kind: "error", Err: classifyAnthropicKind(ev.Error.Type, ev.Error.Message)}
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

func oneEvent(ev StreamEvent) <-chan StreamEvent {
	ch := make(chan StreamEvent, 1)
	ch <- ev
	close(ch)
	return ch
}

func classifyAnthropic(status int, body string) *ProviderErr {
	switch {
	case status == 401 || status == 403:
		return &ProviderErr{Kind: "auth", Status: status, Message: body}
	case status == 429:
		return &ProviderErr{Kind: "rate_limited", Status: status, Message: body}
	case status == 529:
		return &ProviderErr{Kind: "overloaded", Status: status, Message: body}
	case status == 400 && strings.Contains(strings.ToLower(body), "context"):
		return &ProviderErr{Kind: "context_overflow", Status: status, Message: body}
	case status >= 500:
		return &ProviderErr{Kind: "server_5xx", Status: status, Message: body}
	default:
		return &ProviderErr{Kind: "invalid_request", Status: status, Message: body}
	}
}

func classifyAnthropicKind(kind, msg string) *ProviderErr {
	switch kind {
	case "overloaded_error":
		return &ProviderErr{Kind: "overloaded", Message: msg}
	case "rate_limit_error":
		return &ProviderErr{Kind: "rate_limited", Message: msg}
	case "authentication_error":
		return &ProviderErr{Kind: "auth", Message: msg}
	case "invalid_request_error":
		return &ProviderErr{Kind: "invalid_request", Message: msg}
	}
	return &ProviderErr{Kind: "server_5xx", Message: fmt.Sprintf("%s: %s", kind, msg)}
}
