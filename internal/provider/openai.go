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

// Compat options for non-standard endpoints (Plan 08 S2).
type Compat struct {
	MergeConsecutiveUser bool
	SystemAsUser         bool
	ParallelToolCalls    bool
	StrictAlternation    bool
	ReasoningField       string
}

// HTTPDoer is the injectable transport (stdlib only; tests and cassette wrap it).
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// OpenAIChat is a Chat-Completions SSE adapter (openai-chat).
type OpenAIChat struct {
	BaseURL                string
	FullURL                bool
	APIKey                 string
	Model                  string
	Compat                 Compat
	Doer                   HTTPDoer
	Headers                map[string]string
	Query                  map[string]string
	BodyMerge              map[string]any
	BodyOps                []BodyOp
	Caps                   ModelCaps
	HasCaps                bool
	PerModel               map[string]ModelCaps
	PerModelReasoningLevel map[string]string
	MaxOutput              int
	AllowPrivateNetwork    bool
}

func NewOpenAIChat(cfg Config) *OpenAIChat {
	o := &OpenAIChat{
		BaseURL: cfg.BaseURL, FullURL: cfg.FullURL, APIKey: cfg.APIKey, Model: cfg.Model, Compat: cfg.Compat,
		Headers: cfg.Headers, Query: cfg.Query, BodyMerge: cfg.BodyMerge, BodyOps: cfg.BodyOps,
		Caps: cfg.Caps, HasCaps: cfg.HasCaps, PerModel: cfg.PerModel,
		PerModelReasoningLevel: cfg.PerModelReasoningLevel, MaxOutput: cfg.MaxOutput,
		AllowPrivateNetwork: cfg.AllowPrivateNetwork,
	}
	if o.BaseURL == "" {
		o.BaseURL = "https://api.openai.com/v1"
	}
	return o
}

func (o *OpenAIChat) Family() string { return "openai" }

func (o *OpenAIChat) endpoint() string {
	if o.FullURL {
		return o.BaseURL
	}
	return strings.TrimSuffix(o.BaseURL, "/") + "/chat/completions"
}

func (o *OpenAIChat) Capabilities(model string) ModelCaps {
	return Config{Caps: o.Caps, HasCaps: o.HasCaps, PerModel: o.PerModel}.CapsFor(
		model, ModelCaps{Context: 128000, MaxOutput: 4096, Vision: true, ToolUse: true, Reasoning: false, Cache: false})
}

// toChatRequest converts a ModelRequest to chat-completions JSON.
func (o *OpenAIChat) toChatRequest(req ModelRequest) map[string]any {
	msgs := []map[string]any{}
	if req.System != "" {
		if o.Compat.SystemAsUser {
			msgs = append(msgs, map[string]any{"role": "user", "content": "[system: " + req.System + "]"})
		} else {
			msgs = append(msgs, map[string]any{"role": "system", "content": req.System})
		}
	}
	// Optional consecutive-user merge (compat endpoints that reject U/U runs).
	wire := req.Messages
	if o.Compat.MergeConsecutiveUser {
		wire = mergeUserRuns(wire)
	}
	reasoningReplayKey := o.Compat.ReasoningField
	if reasoningReplayKey == "" {
		reasoningReplayKey = "reasoning_content"
	}
	for _, m := range wire {
		switch {
		case len(m.ToolCalls) > 0:
			tc := []map[string]any{}
			for _, t := range m.ToolCalls {
				args := t.ArgsJSON
				if args == "" {
					// Upstream requires a JSON string; empty arguments
					// (e.g. a truncated SSE fragment persisted as a call)
					// are rejected, so default to an empty object.
					args = "{}"
				}
				tc = append(tc, map[string]any{
					"id": t.CallID, "type": "function",
					"function": map[string]any{"name": t.Name, "arguments": args},
				})
			}
			// Omit content when there is no text: explicit null is
			// rejected by strict gateways, and the key is optional
			// when tool_calls are present.
			assistant := map[string]any{"role": "assistant", "tool_calls": tc}
			if m.Text != "" {
				assistant["content"] = m.Text
			}
			if m.Reasoning != "" {
				assistant[reasoningReplayKey] = m.Reasoning
			}
			msgs = append(msgs, assistant)
		case m.ToolResult != nil:
			if o.Compat.StrictAlternation {
				msgs = append(msgs, map[string]any{"role": "user", "content": m.ToolResult.Text})
			} else {
				msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": m.ToolResult.CallID, "content": m.ToolResult.Text})
			}
		default:
			if m.Role == "assistant" && m.Text == "" && m.Reasoning != "" {
				// Standalone reasoning without answer/tool call: skip emitting an empty message.
				continue
			}
			msg := map[string]any{"role": m.Role, "content": m.Text}
			if m.Role == "assistant" && m.Reasoning != "" {
				msg[reasoningReplayKey] = m.Reasoning
			}
			msgs = append(msgs, msg)
		}
	}
	// serial compat: one tool per turn; extras queue for the next step.
	if !o.Compat.ParallelToolCalls {
		// enforcement happens in the agent loop; adapter just declares.
	}
	model := requestModel(req.Model, o.Model)
	effort := NormalizeReasoningEffort(req.ReasoningEffort)
	if effort == "" {
		effort = DefaultReasoningFor(o.PerModelReasoningLevel, model)
	}
	maxOut := o.MaxOutput
	if maxOut <= 0 {
		maxOut = o.Capabilities(model).MaxOutput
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
	body := map[string]any{"model": model, "messages": msgs, "stream": true, "max_tokens": maxOut}
	if effort != "" {
		applyOpenAIChatReasoning(body, o.BaseURL, model, effort)
	}
	if len(req.Tools) > 0 {
		tools := []map[string]any{}
		for _, t := range req.Tools {
			var schema any = map[string]any{}
			_ = json.Unmarshal([]byte(t.SchemaJSON), &schema)
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Description, "parameters": schema}})
		}
		body["tools"] = tools
	}
	return body
}

// applyOpenAIChatReasoning sets vendor-appropriate thinking/reasoning parameters
// on OpenAI-compatible chat-completions payloads. Explicit user body_merge/body_ops
// run afterwards and always win.
func applyOpenAIChatReasoning(body map[string]any, baseURL, model, effort string) {
	base := strings.ToLower(baseURL)
	mod := strings.ToLower(model)
	mapped := effort
	if mapped == "max" {
		mapped = "high"
	}
	switch {
	case strings.Contains(base, "openrouter.ai"):
		if effort == "off" {
			body["reasoning"] = map[string]any{"effort": "none"}
		} else {
			body["reasoning"] = map[string]any{"effort": mapped}
		}
	case strings.Contains(base, "deepseek.com") || strings.Contains(mod, "deepseek"):
		if effort == "off" {
			body["thinking"] = map[string]any{"type": "disabled"}
		} else {
			body["thinking"] = map[string]any{"type": "enabled"}
		}
	case strings.Contains(base, "bigmodel.cn") || strings.Contains(base, "z.ai") || strings.HasPrefix(mod, "glm-"):
		if effort == "off" {
			body["thinking"] = map[string]any{"type": "disabled"}
		} else {
			body["thinking"] = map[string]any{"type": "enabled", "clear_thinking": false}
		}
	case strings.Contains(base, "dashscope") || strings.HasPrefix(mod, "qwen"):
		body["enable_thinking"] = effort != "off"
	default:
		if effort != "off" {
			body["reasoning_effort"] = mapped
		}
	}
}

func mergeUserRuns(in []WireMsg) []WireMsg {
	var out []WireMsg
	for _, m := range in {
		if len(out) > 0 && out[len(out)-1].Role == "user" && m.Role == "user" && m.ToolResult == nil {
			out[len(out)-1].Text += "\n\n" + m.Text
			continue
		}
		out = append(out, m)
	}
	return out
}

// Stream posts the request and translates SSE chunks to StreamEvents.
func (o *OpenAIChat) Stream(ctx context.Context, req ModelRequest) (<-chan StreamEvent, error) {
	if o.Doer == nil {
		if err := guardEndpointWith(ctx, o.endpoint(), o.AllowPrivateNetwork); err != nil {
			ch := make(chan StreamEvent, 1)
			ch <- StreamEvent{Kind: "error", Err: &ProviderErr{Kind: "network", Message: err.Error()}}
			close(ch)
			return ch, nil
		}
	}
	payload := o.toChatRequest(req)
	if len(o.BodyMerge) > 0 {
		payload = MergeBody(payload, o.BodyMerge)
	}
	payload = ApplyOps(payload, o.BodyOps)
	body, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, "POST", o.endpoint(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	for k, v := range o.Headers {
		httpReq.Header.Set(k, v)
	}
	if o.APIKey != "" && httpReq.Header.Get("Authorization") == "" {
		httpReq.Header.Set("Authorization", "Bearer "+o.APIKey)
	}
	// Relay routing: gateways such as the OpenCode Go relay require a stable
	// per-conversation session header. Explicit config headers win; otherwise
	// fall back to the ctxeng session id (the thread id).
	if httpReq.Header.Get("x-opencode-session") == "" {
		if sid, _ := req.Meta["session_id"].(string); sid != "" {
			httpReq.Header.Set("x-opencode-session", sid)
		}
	}
	if len(o.Query) > 0 {
		q := httpReq.URL.Query()
		for k, v := range o.Query {
			q.Set(k, v)
		}
		httpReq.URL.RawQuery = q.Encode()
	}
	doer := o.Doer
	if doer == nil {
		doer = http.DefaultClient
	}
	resp, err := doer.Do(httpReq)
	if err != nil {
		ch := make(chan StreamEvent, 1)
		ch <- StreamEvent{Kind: "error", Err: &ProviderErr{Kind: "network", Message: err.Error()}}
		close(ch)
		return ch, nil
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		ch := make(chan StreamEvent, 1)
		ch <- StreamEvent{Kind: "error", Err: classifyHTTP(resp.StatusCode, string(raw))}
		close(ch)
		return ch, nil
	}
	ch := make(chan StreamEvent, 64)
	go func() {
		defer close(ch)
		defer resp.Body.Close()
		seq := int64(0)
		argsBuf := map[string]*strings.Builder{}
		names := map[string]string{}
		callIdx := map[string]int{}
		order := []string{}
		lastKey := ""
		splitter := &thinkTagSplitter{}
		sawStructuredReasoning := false
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 1024*1024), 1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, ":") {
				continue
			}
			line = strings.TrimPrefix(line, "data:")
			line = strings.TrimSpace(line)
			if line == "[DONE]" {
				break
			}
			var chunk struct {
				Choices []struct {
					Delta struct {
						Content          *string `json:"content"`
						ReasoningContent *string `json:"reasoning_content"`
						Reasoning        *string `json:"reasoning"`
						ReasoningText    *string `json:"reasoning_text"`
						ToolCalls        []struct {
							Index    *int   `json:"index"`
							ID       string `json:"id"`
							Function struct {
								Name      string `json:"name"`
								Arguments string `json:"arguments"`
							} `json:"function"`
						} `json:"tool_calls"`
					} `json:"delta"`
					RawDelta json.RawMessage `json:"-"`
				} `json:"choices"`
				Usage *struct {
					InTok        int64 `json:"in_tok"`
					OutTok       int64 `json:"out_tok"`
					CacheRead    int64 `json:"cache_read"`
					CacheWrite   int64 `json:"cache_write"`
					ReasoningTok int64 `json:"reasoning_tok"`
					// Standard OpenAI Chat Completions usage fields
					PromptTokens        int64 `json:"prompt_tokens"`
					CompletionTokens    int64 `json:"completion_tokens"`
					PromptTokensDetails struct {
						CachedTokens int64 `json:"cached_tokens"`
					} `json:"prompt_tokens_details"`
					CompletionTokensDetails struct {
						ReasoningTokens int64 `json:"reasoning_tokens"`
					} `json:"completion_tokens_details"`
				} `json:"usage"`
			}
			if err := json.Unmarshal([]byte(line), &chunk); err != nil {
				continue // tolerate malformed fragments; final assembly validates
			}
			customReasoning := ""
			if o.Compat.ReasoningField != "" &&
				o.Compat.ReasoningField != "reasoning_content" &&
				o.Compat.ReasoningField != "reasoning" &&
				o.Compat.ReasoningField != "reasoning_text" {
				var rawChunk struct {
					Choices []struct {
						Delta map[string]any `json:"delta"`
					} `json:"choices"`
				}
				if json.Unmarshal([]byte(line), &rawChunk) == nil && len(rawChunk.Choices) > 0 {
					if v, ok := rawChunk.Choices[0].Delta[o.Compat.ReasoningField].(string); ok {
						customReasoning = v
					}
				}
			}
			for _, c := range chunk.Choices {
				// Handle reasoning before content so thinking precedes answer
				// when proxies pack both into one delta. Take only the first
				// non-empty field to prevent duplication across gateways that
				// mirror reasoning_content into reasoning.
				rDelta := customReasoning
				if rDelta == "" && c.Delta.ReasoningContent != nil && *c.Delta.ReasoningContent != "" {
					rDelta = *c.Delta.ReasoningContent
				}
				if rDelta == "" && c.Delta.Reasoning != nil && *c.Delta.Reasoning != "" {
					rDelta = *c.Delta.Reasoning
				}
				if rDelta == "" && c.Delta.ReasoningText != nil && *c.Delta.ReasoningText != "" {
					rDelta = *c.Delta.ReasoningText
				}
				if rDelta != "" {
					sawStructuredReasoning = true
					seq++
					ch <- StreamEvent{Kind: "reasoning_delta", SeqInTurn: seq, Reasoning: rDelta}
				}
				if c.Delta.Content != nil && *c.Delta.Content != "" {
					if sawStructuredReasoning {
						seq++
						ch <- StreamEvent{Kind: "text_delta", SeqInTurn: seq, Text: *c.Delta.Content}
					} else {
						rPart, tPart := splitter.Feed(*c.Delta.Content)
						if rPart != "" {
							seq++
							ch <- StreamEvent{Kind: "reasoning_delta", SeqInTurn: seq, Reasoning: rPart}
						}
						if tPart != "" {
							seq++
							ch <- StreamEvent{Kind: "text_delta", SeqInTurn: seq, Text: tPart}
						}
					}
				}
				for _, tc := range c.Delta.ToolCalls {
					// Reassemble one call from many chunks: the id+name
					// arrive once, follow-up chunks carry arguments only
					// (often with no id). Keying those continuations by
					// chunk position splits one call into a named fragment
					// plus a phantom nameless call, and the phantom's empty
					// function name is rejected upstream (400).
					key := tc.ID
					if key == "" && tc.Index != nil {
						for k, ix := range callIdx {
							if ix == *tc.Index {
								key = k
								break
							}
						}
					}
					if key == "" {
						key = lastKey
					}
					if key == "" {
						key = fmt.Sprintf("idx-%d", len(order))
					}
					_, existed := argsBuf[key]
					if !existed {
						argsBuf[key] = &strings.Builder{}
						order = append(order, key)
						ix := -1
						if tc.Index != nil {
							ix = *tc.Index
						}
						callIdx[key] = ix
						lastKey = key
					} else if tc.ID != "" {
						lastKey = key
					}
					if tc.Function.Name != "" {
						names[key] = tc.Function.Name
					}
					argsBuf[key].WriteString(tc.Function.Arguments)
				}
			}
			if chunk.Usage != nil {
				u := Usage{
					InTok:        chunk.Usage.InTok,
					OutTok:       chunk.Usage.OutTok,
					CacheRead:    chunk.Usage.CacheRead,
					CacheWrite:   chunk.Usage.CacheWrite,
					ReasoningTok: chunk.Usage.ReasoningTok,
				}
				if u.InTok == 0 && chunk.Usage.PromptTokens > 0 {
					u.InTok = chunk.Usage.PromptTokens
				}
				if u.OutTok == 0 && chunk.Usage.CompletionTokens > 0 {
					u.OutTok = chunk.Usage.CompletionTokens
				}
				if u.CacheRead == 0 && chunk.Usage.PromptTokensDetails.CachedTokens > 0 {
					u.CacheRead = chunk.Usage.PromptTokensDetails.CachedTokens
				}
				if u.ReasoningTok == 0 && chunk.Usage.CompletionTokensDetails.ReasoningTokens > 0 {
					u.ReasoningTok = chunk.Usage.CompletionTokensDetails.ReasoningTokens
				}
				ch <- StreamEvent{Kind: "usage", Usage: &u}
			}
		}
		if rTail, tTail := splitter.Flush(); rTail != "" || tTail != "" {
			if rTail != "" {
				seq++
				ch <- StreamEvent{Kind: "reasoning_delta", SeqInTurn: seq, Reasoning: rTail}
			}
			if tTail != "" {
				seq++
				ch <- StreamEvent{Kind: "text_delta", SeqInTurn: seq, Text: tTail}
			}
		}
		for _, id := range order {
			b := argsBuf[id]
			seq++
			raw := b.String()
			var js json.RawMessage
			if json.Unmarshal([]byte(raw), &js) != nil {
				// half-baked JSON: surface as a failed tool result seed downstream
				ch <- StreamEvent{Kind: "tool_call_done", SeqInTurn: seq, CallID: id, ToolCall: &ToolCallFrag{CallID: id, Name: names[id], ArgsJSON: raw}}
				continue
			}
			ch <- StreamEvent{Kind: "tool_call_done", SeqInTurn: seq, CallID: id, ToolCall: &ToolCallFrag{CallID: id, Name: names[id], ArgsJSON: raw}}
		}
		ch <- StreamEvent{Kind: "done", SeqInTurn: seq + 1}
	}()
	return ch, nil
}

// classifyHTTP maps status codes to ProviderErr kinds (Plan 08 S4).
func classifyHTTP(status int, body string) *ProviderErr {
	switch {
	case status == 401 || status == 403:
		return &ProviderErr{Kind: "auth", Status: status, Message: body}
	case status == 429:
		return &ProviderErr{Kind: "rate_limited", Status: status, Message: body}
	case status == 400 && strings.Contains(strings.ToLower(body), "context"):
		return &ProviderErr{Kind: "context_overflow", Status: status, Message: body}
	case status >= 500:
		return &ProviderErr{Kind: "server_5xx", Status: status, Message: body}
	default:
		return &ProviderErr{Kind: "invalid_request", Status: status, Message: body}
	}
}
