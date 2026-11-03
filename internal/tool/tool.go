package tool

import "context"

// Tool is a single callable capability (see Plan 07).
type Tool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	SchemaJSON  string `json:"schema_json"`
	ReadOnly    bool   `json:"read_only"`
	OpenWorld   bool   `json:"open_world"`
}

type Call struct {
	Name     string `json:"name"`
	ArgsJSON string `json:"args_json"`
	CallID   string `json:"call_id"`
}

type Result struct {
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	OK        bool   `json:"ok"`
	Text      string `json:"text"`
	Error     string `json:"error,omitempty"`
	LatencyMs int64  `json:"latency_ms"`
}

// Registry resolves tools by name.
type Registry interface {
	List() []Tool
	Get(name string) (Tool, bool)
	Invoke(ctx context.Context, call Call) (Result, error)
}

type StaticRegistry struct {
	tools map[string]Tool
	fn    func(ctx context.Context, call Call) (Result, error)
}

func NewStatic(tools []Tool, fn func(ctx context.Context, call Call) (Result, error)) *StaticRegistry {
	m := map[string]Tool{}
	for _, t := range tools {
		m[t.Name] = t
	}
	return &StaticRegistry{tools: m, fn: fn}
}

func (r *StaticRegistry) List() []Tool {
	out := make([]Tool, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, t)
	}
	return out
}

func (r *StaticRegistry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

func (r *StaticRegistry) Invoke(ctx context.Context, call Call) (Result, error) {
	if r.fn != nil {
		return r.fn(ctx, call)
	}
	return Result{CallID: call.CallID, Name: call.Name, OK: true, Text: "ok"}, nil
}
