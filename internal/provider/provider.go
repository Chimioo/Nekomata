package provider

import (
	"context"
	"fmt"
	"sync"
)

// ModelCaps describes model abilities (see Plan 08 S1).
type ModelCaps struct {
	Context           int  `json:"context"`
	MaxOutput         int  `json:"max_output"`
	Vision            bool `json:"vision"`
	ToolUse           bool `json:"tool_use"`
	Reasoning         bool `json:"reasoning"`
	Cache             bool `json:"cache"`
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
	CallID   string `json:"call_id"`
	Name     string `json:"name"`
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
	Kind      string        `json:"kind"`
	SeqInTurn int64         `json:"seq_in_turn"`
	CallID    string        `json:"call_id,omitempty"`
	Text      string        `json:"text,omitempty"`
	Reasoning string        `json:"reasoning,omitempty"`
	ToolCall  *ToolCallFrag `json:"tool_call,omitempty"`
	Usage     *Usage        `json:"usage,omitempty"`
	Err       *ProviderErr  `json:"err,omitempty"`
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
	Role       string          `json:"role"`
	Text       string          `json:"text,omitempty"`
	ToolCalls  []ToolCallFrag  `json:"tool_calls,omitempty"`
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
	ID     string   `json:"id"`
	Models []string `json:"models"`
}

// BodyOp is one RFC6902 JSON Patch operation (Plan 08 §2).
type BodyOp struct {
	Op    string
	Path  string
	Value any
	From  string
}

// Config is the provider-layer view of one provider config entry.
// It is intentionally defined here (not imported from internal/config) to
// preserve the dependency rule in Plan 00 §2.
type Config struct {
	ID        string
	APIType   string // openai-chat|openai-responses|anthropic|gemini|compat
	BaseURL   string
	APIKey    string
	Model     string
	Headers   map[string]string
	Query     map[string]string
	BodyMerge map[string]any
	BodyOps   []BodyOp
	Compat    Compat
	Caps      ModelCaps
	HasCaps   bool
	MaxOutput int
}

// New builds the adapter for a Config.APIType.
func New(cfg Config) (Provider, error) {
	switch cfg.APIType {
	case "", "openai-chat", "compat", "openai":
		return NewOpenAIChat(cfg), nil
	case "openai-responses":
		return NewOpenAIResponses(cfg), nil
	case "anthropic":
		return NewAnthropic(cfg), nil
	case "gemini":
		return NewGemini(cfg), nil
	default:
		return nil, fmt.Errorf("unknown api_type: %s", cfg.APIType)
	}
}

// HubImpl is the in-memory provider registry.
type HubImpl struct {
	mu        sync.RWMutex
	providers map[string]Provider
	models    map[string][]string
}

func NewHub() *HubImpl {
	return &HubImpl{providers: map[string]Provider{}, models: map[string][]string{}}
}

func (h *HubImpl) Add(id string, p Provider, models []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.providers[id] = p
	h.models[id] = models
}

func (h *HubImpl) Get(providerID, model string) (Provider, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	p, ok := h.providers[providerID]
	if !ok {
		return nil, fmt.Errorf("provider not found: %s", providerID)
	}
	return p, nil
}

func (h *HubImpl) List() []Info {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]Info, 0, len(h.providers))
	for id, models := range h.models {
		out = append(out, Info{ID: id, Models: models})
	}
	return out
}
