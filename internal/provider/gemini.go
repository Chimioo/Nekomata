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

// Gemini is the Google Generative Language streamGenerateContent adapter.
type Gemini struct {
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

func NewGemini(cfg Config) *Gemini {
	g := &Gemini{
		BaseURL: cfg.BaseURL, FullURL: cfg.FullURL, APIKey: cfg.APIKey, Model: cfg.Model,
		Headers: cfg.Headers, Query: cfg.Query, BodyMerge: cfg.BodyMerge, BodyOps: cfg.BodyOps,
		Caps: cfg.Caps, HasCaps: cfg.HasCaps, PerModel: cfg.PerModel,
		PerModelReasoningLevel: cfg.PerModelReasoningLevel, MaxOutput: cfg.MaxOutput,
		AllowPrivateNetwork: cfg.AllowPrivateNetwork,
	}
	if g.BaseURL == "" {
		g.BaseURL = "https://generativelanguage.googleapis.com/v1beta"
	}
	return g
}

func (g *Gemini) Family() string { return "gemini" }

func (g *Gemini) Capabilities(model string) ModelCaps {
	return Config{Caps: g.Caps, HasCaps: g.HasCaps, PerModel: g.PerModel}.CapsFor(
		model, ModelCaps{Context: 1000000, MaxOutput: 8192, Vision: true, ToolUse: true, Reasoning: true, Cache: true})
}

func (g *Gemini) toRequest(req ModelRequest) map[string]any {
	body := map[string]any{}
	if req.System != "" {
		body["systemInstruction"] = map[string]any{"parts": []any{map[string]any{"text": req.System}}}
	}
	var contents []map[string]any
	appendPart := func(role string, part map[string]any) {
		if len(contents) > 0 && contents[len(contents)-1]["role"] == role {
			parts := contents[len(contents)-1]["parts"].([]any)
			contents[len(contents)-1]["parts"] = append(parts, part)
			return
		}
		contents = append(contents, map[string]any{"role": role, "parts": []any{part}})
	}
	for _, m := range req.Messages {
		switch {
		case m.ToolResult != nil:
			appendPart("user", map[string]any{"functionResponse": map[string]any{
				"name": m.ToolResult.Name, "response": map[string]any{"result": m.ToolResult.Text, "ok": m.ToolResult.OK},
			}})
		case len(m.ToolCalls) > 0:
			if m.Text != "" {
				appendPart("model", map[string]any{"text": m.Text})
			}
			for _, tc := range m.ToolCalls {
				var args any = map[string]any{}
				if tc.ArgsJSON != "" {
					_ = json.Unmarshal([]byte(tc.ArgsJSON), &args)
				}
				appendPart("model", map[string]any{"functionCall": map[string]any{"name": tc.Name, "args": args}})
			}
		default:
			role := "user"
			if m.Role == "assistant" {
				role = "model"
			}
			if m.Text != "" {
				appendPart(role, map[string]any{"text": m.Text})
			}
		}
	}
	body["contents"] = contents
	if len(req.Tools) > 0 {
		var decls []map[string]any
		for _, t := range req.Tools {
			var schema any = map[string]any{"type": "object"}
			_ = json.Unmarshal([]byte(t.SchemaJSON), &schema)
			decls = append(decls, map[string]any{"name": t.Name, "description": t.Description, "parameters": schema})
		}
		body["tools"] = []map[string]any{{"functionDeclarations": decls}}
	}
	genCfg := map[string]any{}
	if g.MaxOutput > 0 {
		genCfg["maxOutputTokens"] = g.MaxOutput
	}
	model := requestModel(req.Model, g.Model)
	effort := NormalizeReasoningEffort(req.ReasoningEffort)
	if effort == "" {
		effort = DefaultReasoningFor(g.PerModelReasoningLevel, model)
	}
	if effort == "off" {
		if usesGeminiThinkingLevel(model) {
			genCfg["thinkingConfig"] = map[string]any{"thinkingLevel": "MINIMAL"}
		} else {
			genCfg["thinkingConfig"] = map[string]any{"thinkingBudget": 0}
		}
	} else if effort != "" {
		tc := map[string]any{"includeThoughts": true}
		if usesGeminiThinkingLevel(model) {
			switch effort {
			case "low":
				tc["thinkingLevel"] = "LOW"
			case "medium":
				tc["thinkingLevel"] = "MEDIUM"
			default:
				tc["thinkingLevel"] = "HIGH"
			}
		} else {
			switch effort {
			case "low":
				tc["thinkingBudget"] = 2048
			case "medium":
				tc["thinkingBudget"] = 8192
			case "high":
				tc["thinkingBudget"] = 24576
			case "max":
				tc["thinkingBudget"] = 32768
			}
		}
		genCfg["thinkingConfig"] = tc
	}
	if len(genCfg) > 0 {
		body["generationConfig"] = genCfg
	}
	return body
}

// usesGeminiThinkingLevel reports whether a Gemini model uses discrete
// thinkingLevel (Gemini 3/4+, Gemma 4) rather than token thinkingBudget (2.5).
func usesGeminiThinkingLevel(model string) bool {
	id := strings.ToLower(model)
	return strings.Contains(id, "gemini-3") ||
		strings.Contains(id, "gemini-4") ||
		id == "gemini-flash-latest" ||
		id == "gemini-flash-lite-latest" ||
		strings.Contains(id, "gemma-4") ||
		strings.Contains(id, "gemma4")
}

func (g *Gemini) Stream(ctx context.Context, req ModelRequest) (<-chan StreamEvent, error) {
	if g.Doer == nil {
		if err := guardEndpointWith(ctx, g.BaseURL, g.AllowPrivateNetwork); err != nil {
			ch := make(chan StreamEvent, 1)
			ch <- StreamEvent{Kind: "error", Err: &ProviderErr{Kind: "network", Message: err.Error()}}
			close(ch)
			return ch, nil
		}
	}
	payload := g.toRequest(req)
	if len(g.BodyMerge) > 0 {
		payload = MergeBody(payload, g.BodyMerge)
	}
	payload = ApplyOps(payload, g.BodyOps)
	raw, _ := json.Marshal(payload)
	url := ""
	if g.FullURL {
		url = g.BaseURL
	} else {
		url = strings.TrimSuffix(g.BaseURL, "/") + "/models/" + requestModel(req.Model, g.Model) + ":streamGenerateContent?alt=sse"
	}
	if g.APIKey != "" {
		url += "&key=" + g.APIKey
	}
	httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	for k, v := range g.Headers {
		httpReq.Header.Set(k, v)
	}
	if len(g.Query) > 0 {
		q := httpReq.URL.Query()
		for k, v := range g.Query {
			q.Set(k, v)
		}
		httpReq.URL.RawQuery = q.Encode()
	}
	doer := g.Doer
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
		callN := 0
		var usage Usage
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
			var chunk struct {
				Candidates []struct {
					Content struct {
						Parts []struct {
							Text             string `json:"text"`
							Thought          bool   `json:"thought"`
							ThoughtSignature string `json:"thoughtSignature"`
							FunctionCall     *struct {
								Name string          `json:"name"`
								Args json.RawMessage `json:"args"`
							} `json:"functionCall"`
						} `json:"parts"`
					} `json:"content"`
					FinishReason string `json:"finishReason"`
				} `json:"candidates"`
				UsageMetadata struct {
					PromptTokenCount        int64 `json:"promptTokenCount"`
					CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
					CachedContentTokenCount int64 `json:"cachedContentTokenCount"`
					ThoughtsTokenCount      int64 `json:"thoughtsTokenCount"`
				} `json:"usageMetadata"`
				Error *struct {
					Message string `json:"message"`
					Status  string `json:"status"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(data), &chunk); err != nil {
				continue
			}
			if chunk.Error != nil {
				kind := "server_5xx"
				if chunk.Error.Status == "UNAUTHENTICATED" {
					kind = "auth"
				} else if chunk.Error.Status == "RESOURCE_EXHAUSTED" {
					kind = "rate_limited"
				}
				ch <- StreamEvent{Kind: "error", Err: &ProviderErr{Kind: kind, Message: chunk.Error.Message}}
				return
			}
			for _, cand := range chunk.Candidates {
				for _, part := range cand.Content.Parts {
					if part.Thought {
						if part.Text != "" {
							seq++
							ch <- StreamEvent{Kind: "reasoning_delta", SeqInTurn: seq, Reasoning: part.Text, Signature: part.ThoughtSignature}
						} else if part.ThoughtSignature != "" {
							seq++
							ch <- StreamEvent{Kind: "reasoning_signature", SeqInTurn: seq, Signature: part.ThoughtSignature}
						}
					} else if part.Text != "" {
						seq++
						ch <- StreamEvent{Kind: "text_delta", SeqInTurn: seq, Text: part.Text}
					}
					if part.FunctionCall != nil {
						callN++
						id := fmt.Sprintf("gemini_%d", callN)
						args := string(part.FunctionCall.Args)
						if args == "" {
							args = "{}"
						}
						seq++
						ch <- StreamEvent{Kind: "tool_call_done", SeqInTurn: seq, CallID: id,
							ToolCall: &ToolCallFrag{CallID: id, Name: part.FunctionCall.Name, ArgsJSON: args}}
					}
				}
			}
			u := chunk.UsageMetadata
			if u.PromptTokenCount > 0 || u.CandidatesTokenCount > 0 {
				usage = Usage{InTok: u.PromptTokenCount, OutTok: u.CandidatesTokenCount,
					CacheRead: u.CachedContentTokenCount, ReasoningTok: u.ThoughtsTokenCount}
			}
		}
		if usage.InTok > 0 || usage.OutTok > 0 {
			ch <- StreamEvent{Kind: "usage", SeqInTurn: seq, Usage: &usage}
		}
		seq++
		ch <- StreamEvent{Kind: "done", SeqInTurn: seq}
	}()
	return ch, nil
}
