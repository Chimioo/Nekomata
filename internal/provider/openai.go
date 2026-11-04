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
}

// HTTPDoer is the injectable transport (stdlib only; tests and cassette wrap it).
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// OpenAIChat is a Chat-Completions SSE adapter (openai-chat).
type OpenAIChat struct {
	BaseURL   string
	APIKey    string
	Model     string
	Compat    Compat
	Doer      HTTPDoer
	Headers   map[string]string
	Query     map[string]string
	BodyMerge map[string]any
	BodyOps   []BodyOp
	Caps      ModelCaps
	HasCaps   bool
	MaxOutput int
}

func NewOpenAIChat(cfg Config) *OpenAIChat {
	o := &OpenAIChat{
		BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, Model: cfg.Model, Compat: cfg.Compat,
		Headers: cfg.Headers, Query: cfg.Query, BodyMerge: cfg.BodyMerge, BodyOps: cfg.BodyOps,
		Caps: cfg.Caps, HasCaps: cfg.HasCaps, MaxOutput: cfg.MaxOutput,
	}
	if o.BaseURL == "" {
		o.BaseURL = "https://api.openai.com/v1"
	}
	return o
}

func (o *OpenAIChat) Family() string { return "openai" }

func (o *OpenAIChat) Capabilities(model string) ModelCaps {
	if o.HasCaps {
		return o.Caps
	}
	return ModelCaps{Context: 128000, MaxOutput: 4096, Vision: true, ToolUse: true, Reasoning: false, Cache: false}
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
	for _, m := range wire {
		switch {
		case len(m.ToolCalls) > 0:
			tc := []map[string]any{}
			for _, t := range m.ToolCalls {
				tc = append(tc, map[string]any{
					"id": t.CallID, "type": "function",
					"function": map[string]any{"name": t.Name, "arguments": t.ArgsJSON},
				})
			}
			msgs = append(msgs, map[string]any{"role": "assistant", "content": nil, "tool_calls": tc})
		case m.ToolResult != nil:
			if o.Compat.StrictAlternation {
				msgs = append(msgs, map[string]any{"role": "user", "content": m.ToolResult.Text})
			} else {
				msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": m.ToolResult.CallID, "content": m.ToolResult.Text})
			}
		default:
			msgs = append(msgs, map[string]any{"role": m.Role, "content": m.Text})
		}
	}
	// serial compat: one tool per turn; extras queue for the next step.
	if !o.Compat.ParallelToolCalls {
		// enforcement happens in the agent loop; adapter just declares.
	}
	maxOut := o.MaxOutput
	if maxOut <= 0 {
		maxOut = 4096
	}
	body := map[string]any{"model": o.Model, "messages": msgs, "stream": true, "max_tokens": maxOut}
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
	payload := o.toChatRequest(req)
	if len(o.BodyMerge) > 0 {
		payload = MergeBody(payload, o.BodyMerge)
	}
	payload = ApplyOps(payload, o.BodyOps)
	body, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(o.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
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
						Content   *string `json:"content"`
						ToolCalls []struct {
							ID       string `json:"id"`
							Function struct {
								Name      string `json:"name"`
								Arguments string `json:"arguments"`
							} `json:"function"`
						} `json:"tool_calls"`
					} `json:"delta"`
				} `json:"choices"`
				Usage *Usage `json:"usage"`
			}
			if err := json.Unmarshal([]byte(line), &chunk); err != nil {
				continue // tolerate malformed fragments; final assembly validates
			}
			for _, c := range chunk.Choices {
				if c.Delta.Content != nil && *c.Delta.Content != "" {
					seq++
					ch <- StreamEvent{Kind: "text_delta", SeqInTurn: seq, Text: *c.Delta.Content}
				}
				for i, tc := range c.Delta.ToolCalls {
					key := tc.ID
					if key == "" {
						key = fmt.Sprintf("idx-%d", i)
					}
					if _, ok := argsBuf[key]; !ok {
						argsBuf[key] = &strings.Builder{}
					}
					if tc.Function.Name != "" {
						names[key] = tc.Function.Name
					}
					argsBuf[key].WriteString(tc.Function.Arguments)
				}
			}
			if chunk.Usage != nil {
				ch <- StreamEvent{Kind: "usage", Usage: chunk.Usage}
			}
		}
		for id, b := range argsBuf {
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
