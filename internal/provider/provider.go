package provider

import "context"

// ModelCaps describes model abilities (see Plan 08 S1).
type ModelCaps struct {
	Context         int  `json:"context"`
	MaxOutput       int  `json:"max_output"`
	Vision          bool `json:"vision"`
	ToolUse         bool `json:"tool_use"`
	Reasoning       bool `json:"reasoning"`
	Cache           bool `json:"cache"`
	StrictAlternation bool `json:"strict_alternation"`
}

type Usage struct {
	InTok        int64 `json:"in_tok"`
	OutTok       int64 `json:"out_tok"`
	CacheRead    int64 `json:"cache_read"`
	CacheWrite   int64 `json:"cache_write"`
	ReasoningTok int64 `json:"reasoning_tok"`
}

type ToolCallFrag struct {
	CallID string `json:"call_id"`
	Name   string `json:"name"`
	ArgsJSON string `json:"args_json"`
}

type ProviderErr struct {
	Kind         string `json:"kind"`
	Status       int    `json:"status"`
	Message      string `json:"message"`
	RetryAfterMs *int64 `json:"retry_after_ms,omitempty"`
}

func (e *ProviderErr) Error() string { return e.Kind + ": " + e.Message }

type StreamEvent struct {
	Kind     string        `json:"kind"`
	SeqInTurn int64        `json:"seq_in_turn"`
	CallID   string        `json:"call_id,omitempty"`
	Text     string        `json:"text,omitempty"`
	Reasoning string       `json:"reasoning,omitempty"`
	ToolCall *ToolCallFrag `json:"tool_call,omitempty"`
	Usage    *Usage        `json:"usage,omitempty"`
	Err      *ProviderErr  `json:"err,omitempty"`
}

// ModelRequest is the wire-ready prompt (built by ctxeng).
type ModelRequest struct {
	System           string         `json:"system"`
	Messages         []WireMsg      `json:"messages"`
	Tools            []ToolDef      `json:"tools"`
	CacheBreakpoints []int          `json:"cache_breakpoints,omitempty"`
	Meta             map[string]any `json:"meta,omitempty"`
}

type WireMsg struct {
	Role       string         `json:"role"`
	Text       string         `json:"text,omitempty"`
	ToolCalls  []ToolCallFrag `json:"tool_calls,omitempty"`
	ToolResult *ToolResultWire `json:"tool_result,omitempty"`
}

type ToolResultWire struct {
	CallID string `json:"call_id"`
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Text   string `json:"text"`
}

type ToolDef struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	SchemaJSON  string `json:"schema_json"`
}

// Provider streams completions.
type Provider interface {
	Stream(ctx context.Context, req ModelRequest) (<-chan StreamEvent, error)
	Capabilities(model string) ModelCaps
	Family() string
}

type Hub interface {
	Get(providerID, model string) (Provider, error)
	List() []Info
}

type Info struct {
	ID     string `json:"id"`
	Models []string `json:"models"`
}
