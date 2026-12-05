package tool

import (
	"context"
	"fmt"
	"sync"
)

// Tool is a single callable capability (see Plan 07).
type Tool struct {
	Name          string `json:"name"`
	Description   string `json:"description"`
	SchemaJSON    string `json:"schema_json"`
	ReadOnly      bool   `json:"read_only"`
	Destructive   bool   `json:"destructive"`
	Idempotent    bool   `json:"idempotent"`
	OpenWorld     bool   `json:"open_world"`
	NeedsApproval bool   `json:"needs_approval"`
	// MCP metadata (empty for builtins).
	MCPServer string `json:"mcp_server,omitempty"`
	MCPTool   string `json:"mcp_tool,omitempty"`
}

type Call struct {
	Name     string `json:"name"`
	ArgsJSON string `json:"args_json"`
	CallID   string `json:"call_id"`
}

type Result struct {
	CallID    string   `json:"call_id"`
	Name      string   `json:"name"`
	OK        bool     `json:"ok"`
	Text      string   `json:"text"`
	Error     string   `json:"error,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	Blobs     []string `json:"blobs,omitempty"`
	LatencyMs int64    `json:"latency_ms"`
}

// Handler is the callable body of a tool.
type Handler func(ctx context.Context, call Call) (Result, error)

// Registry resolves tools by name.
type Registry interface {
	List() []Tool
	Get(name string) (Tool, bool)
	Invoke(ctx context.Context, call Call) (Result, error)
	Register(t Tool, h Handler) error
}

type entry struct {
	tool Tool
	fn   Handler
}

// DynamicRegistry holds builtin and MCP tools; safe for concurrent reads.
type DynamicRegistry struct {
	mu    sync.RWMutex
	tools map[string]entry
}

func NewDynamic() *DynamicRegistry { return &DynamicRegistry{tools: map[string]entry{}} }

func (r *DynamicRegistry) Register(t Tool, h Handler) error {
	if t.Name == "" {
		return fmt.Errorf("tool name required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[t.Name]; exists {
		return fmt.Errorf("duplicate tool: %s", t.Name)
	}
	r.tools[t.Name] = entry{tool: t, fn: h}
	return nil
}

// UnregisterWhere removes all tools matching pred (used by live MCP sync).
func (r *DynamicRegistry) UnregisterWhere(pred func(Tool) bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for name, e := range r.tools {
		if pred(e.tool) {
			delete(r.tools, name)
		}
	}
}

func (r *DynamicRegistry) List() []Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Tool, 0, len(r.tools))
	for _, e := range r.tools {
		out = append(out, e.tool)
	}
	return out
}

func (r *DynamicRegistry) Get(name string) (Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.tools[name]
	return e.tool, ok
}

func (r *DynamicRegistry) Invoke(ctx context.Context, call Call) (Result, error) {
	r.mu.RLock()
	e, ok := r.tools[call.Name]
	r.mu.RUnlock()
	if !ok {
		return Result{CallID: call.CallID, Name: call.Name, OK: false, Error: "unknown tool: " + call.Name}, nil
	}
	if e.fn == nil {
		return Result{CallID: call.CallID, Name: call.Name, OK: true, Text: "ok"}, nil
	}
	res, err := e.fn(ctx, call)
	if err != nil {
		return Result{CallID: call.CallID, Name: call.Name, OK: false, Error: err.Error()}, nil
	}
	res.CallID = call.CallID
	res.Name = call.Name
	return res, nil
}

// Filter returns a registry restricted to fn(name, tool) == true.
func (r *DynamicRegistry) Filter(keep func(Tool) bool) *DynamicRegistry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := NewDynamic()
	for name, e := range r.tools {
		if keep == nil || keep(e.tool) {
			out.tools[name] = e
		}
	}
	return out
}

// StaticRegistry is the M0-compatible registry used by tests and simple wiring.
type StaticRegistry struct {
	mu    sync.RWMutex
	tools map[string]Tool
	fn    Handler
}

func NewStatic(tools []Tool, fn Handler) *StaticRegistry {
	m := map[string]Tool{}
	for _, t := range tools {
		m[t.Name] = t
	}
	return &StaticRegistry{tools: m, fn: fn}
}

func (r *StaticRegistry) List() []Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Tool, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, t)
	}
	return out
}

func (r *StaticRegistry) Get(name string) (Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

func (r *StaticRegistry) Register(t Tool, h Handler) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.tools[t.Name]; ok {
		return fmt.Errorf("duplicate tool: %s", t.Name)
	}
	r.tools[t.Name] = t
	if h != nil && r.fn == nil {
		r.fn = h
	}
	return nil
}

func (r *StaticRegistry) Invoke(ctx context.Context, call Call) (Result, error) {
	r.mu.RLock()
	_, ok := r.tools[call.Name]
	fn := r.fn
	r.mu.RUnlock()
	if !ok {
		return Result{CallID: call.CallID, Name: call.Name, OK: false, Error: "unknown tool: " + call.Name}, nil
	}
	if fn != nil {
		return fn(ctx, call)
	}
	return Result{CallID: call.CallID, Name: call.Name, OK: true, Text: "ok"}, nil
}
