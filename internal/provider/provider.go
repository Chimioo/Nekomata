package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"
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
	Signature string        `json:"signature,omitempty"`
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
	// Model is the actual request model id for this turn (set by the agent
	// from the resolved profile/override; adapters fall back to their
	// provider-level Model when empty, e.g. in unit tests).
	Model string `json:"model,omitempty"`
	// ReasoningEffort requests thinking/chain-of-thought effort for this turn:
	// "" (auto/unset), "off", "low", "medium", "high", or "max".
	ReasoningEffort string         `json:"reasoning_effort,omitempty"`
	Meta            map[string]any `json:"meta,omitempty"`
}

// NormalizeReasoningEffort canonicalizes user/config reasoning levels.
// Returns "" for unset/auto, "off" for disabled, or one of low|medium|high|max.
func NormalizeReasoningEffort(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto", "default":
		return ""
	case "off", "none", "disabled", "false":
		return "off"
	case "minimal", "low":
		return "low"
	case "medium", "mid", "med":
		return "medium"
	case "high":
		return "high"
	case "max", "xhigh", "very_high":
		return "max"
	default:
		return ""
	}
}

// requestModel resolves the effective model id: per-request first,
// provider-level default second.
func requestModel(reqModel, providerModel string) string {
	if reqModel != "" {
		return reqModel
	}
	return providerModel
}

type WireMsg struct {
	Role               string          `json:"role"`
	Text               string          `json:"text,omitempty"`
	Reasoning          string          `json:"reasoning,omitempty"`
	ReasoningSignature string          `json:"reasoning_signature,omitempty"`
	ToolCalls          []ToolCallFrag  `json:"tool_calls,omitempty"`
	ToolResult         *ToolResultWire `json:"tool_result,omitempty"`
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
	FullURL   bool // when true, POST base_url as-is (no /chat/completions suffix)
	APIKey    string
	Model     string
	Headers   map[string]string
	Query     map[string]string
	BodyMerge map[string]any
	BodyOps   []BodyOp
	Compat    Compat
	Caps      ModelCaps
	HasCaps   bool
	// PerModel carries per-model window/capability overrides keyed by the
	// actual request model id (from providers.<id>.models in config).
	PerModel map[string]ModelCaps
	// PerModelReasoningLevel holds configured default reasoning_level per model
	// (e.g. "high", "low,high,max"). Single levels apply when a turn doesn't
	// specify an explicit override.
	PerModelReasoningLevel map[string]string
	MaxOutput              int
	AllowPrivateNetwork    bool
}

// DefaultReasoningFor returns a single configured reasoning level for model,
// or "" when unset or when the config lists multiple choices (e.g. "low,high,max").
func DefaultReasoningFor(levels map[string]string, model string) string {
	if len(levels) == 0 || model == "" {
		return ""
	}
	raw := strings.TrimSpace(levels[model])
	if raw == "" || strings.Contains(raw, ",") {
		return ""
	}
	return NormalizeReasoningEffort(raw)
}

// CapsFor returns the effective caps for one model: per-model override first,
// then provider-wide caps, then fallback.
func (c Config) CapsFor(model string, fallback ModelCaps) ModelCaps {
	if c.PerModel != nil {
		if m, ok := c.PerModel[model]; ok {
			if m.Context != 0 || m.MaxOutput != 0 || m.Vision || m.ToolUse || m.Reasoning || m.Cache || m.StrictAlternation {
				return m
			}
		}
	}
	if c.HasCaps {
		return c.Caps
	}
	return fallback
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

// Replace is Add under a sync-friendly name (full provider replace).
func (h *HubImpl) Replace(id string, p Provider, models []string) {
	h.Add(id, p, models)
}

// Remove drops one provider (provider/delete + config hot reload).
func (h *HubImpl) Remove(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.providers, id)
	delete(h.models, id)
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
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
