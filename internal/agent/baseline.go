package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nekomata/internal/domain"
	"nekomata/internal/provider"
)

// Baseline agent capabilities (pi/opencode parity).
//
// todowrite tracks multi-step work like opencode's experimental todo tool;
// skill loads skill instructions on demand like opencode's skill tool;
// subagent spawns a child thread with fresh context like opencode's subagent
// tool (synchronous baseline: it runs to completion and returns the result).
// LoadProjectContext assembles pi-style AGENTS.md/CLAUDE.md context files.

const (
	todowriteName = "todowrite"
	skillName     = "skill"
	subagentName  = "subagent"

	// maxSubagentDepth mirrors opencode's default subagent_depth=1: a
	// primary turn may spawn a subagent, but the child may not spawn its own.
	maxSubagentDepth = 1
	// maxSubagentWall bounds one synchronous child run.
	maxSubagentWall = 3 * time.Minute
	// maxContextFiles caps AGENTS.md/CLAUDE.md injection per request.
	maxContextFiles = 24 * 1024
)

// TodoItem is one todowrite entry (opencode-compatible statuses).
type TodoItem struct {
	Content string `json:"content"`
	Status  string `json:"status"` // pending|in_progress|completed|cancelled
}

func validTodoStatus(s string) bool {
	switch s {
	case "pending", "in_progress", "completed", "cancelled":
		return true
	}
	return false
}

// summarizeTodos mirrors opencode's tool-todo summary line.
func summarizeTodos(todos []TodoItem) string {
	if len(todos) == 0 {
		return "Todos cleared"
	}
	count := func(status string) int {
		n := 0
		for _, t := range todos {
			if t.Status == status {
				n++
			}
		}
		return n
	}
	parts := []string{itoa(count("completed")) + "/" + itoa(len(todos)) + " completed"}
	for _, s := range []string{"in_progress", "pending", "cancelled"} {
		if n := count(s); n > 0 {
			parts = append(parts, itoa(n)+" "+strings.ReplaceAll(s, "_", " "))
		}
	}
	out := "Todos updated: " + strings.Join(parts, ", ")
	var active []string
	for _, t := range todos {
		if t.Status == "in_progress" {
			active = append(active, t.Content)
		}
	}
	if len(active) > 0 {
		out += ". In progress: " + strings.Join(active, ", ")
	}
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func todowriteDef() provider.ToolDef {
	return provider.ToolDef{
		Name:        todowriteName,
		Description: "Track multi-step work. Pass the full updated list on every call; statuses pending|in_progress|completed|cancelled. Keep exactly one task in_progress.",
		SchemaJSON:  `{"type":"object","properties":{"todos":{"type":"array","items":{"type":"object","properties":{"content":{"type":"string"},"status":{"type":"string"}},"required":["content","status"]}}},"required":["todos"]}`,
	}
}

func skillDef() provider.ToolDef {
	return provider.ToolDef{
		Name:        skillName,
		Description: "Load a specialized skill's instructions into context. The id must match an available skill from the catalog.",
		SchemaJSON:  `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`,
	}
}

func subagentDef() provider.ToolDef {
	return provider.ToolDef{
		Name:        subagentName,
		Description: "Spawn a child agent in a fresh sub-session for independent exploration or research. Runs to completion and returns its result as the tool result. New sessions start with fresh context: include all relevant context in prompt.",
		SchemaJSON:  `{"type":"object","properties":{"description":{"type":"string"},"prompt":{"type":"string"},"model":{"type":"string"},"sessionID":{"type":"string"}},"required":["description","prompt"]}`,
	}
}

// agentToolDefs returns the baseline model tools (always advertised).
func agentToolDefs() []provider.ToolDef {
	return []provider.ToolDef{todowriteDef(), skillDef(), subagentDef()}
}

// appendAgentTools adds baseline tools missing from the wire catalog
// (dedupe by name so registries can override them later).
func appendAgentTools(wire []provider.ToolDef) []provider.ToolDef {
	seen := map[string]bool{}
	for _, w := range wire {
		seen[w.Name] = true
	}
	for _, d := range agentToolDefs() {
		if !seen[d.Name] {
			wire = append(wire, d)
		}
	}
	return wire
}

// withoutSubagent drops the subagent tool (depth limit reached).
func withoutSubagent(wire []provider.ToolDef) []provider.ToolDef {
	out := wire[:0]
	for _, w := range wire {
		if w.Name != subagentName {
			out = append(out, w)
		}
	}
	return out
}

type subDepthKey struct{}

// withSubDepth tracks nesting for the depth-1 gate.
func withSubDepth(ctx context.Context, d int) context.Context {
	return context.WithValue(ctx, subDepthKey{}, d)
}

func subDepthFrom(ctx context.Context) int {
	if v, ok := ctx.Value(subDepthKey{}).(int); ok {
		return v
	}
	return 0
}

// handleTodoWrite serves todowrite locally (read-only bookkeeping, no approval).
func (r *Runtime) handleTodoWrite(ctx context.Context, threadID string, turnID *string, tc provider.ToolCallFrag) bool {
	if tc.Name != todowriteName {
		return false
	}
	var args struct {
		Todos []TodoItem `json:"todos"`
	}
	if err := json.Unmarshal([]byte(tc.ArgsJSON), &args); err != nil {
		_ = r.recordToolResult(ctx, threadID, turnID, tc, false, "", "bad args: "+err.Error())
		return true
	}
	if args.Todos == nil {
		args.Todos = []TodoItem{}
	}
	for i, t := range args.Todos {
		if strings.TrimSpace(t.Content) == "" {
			_ = r.recordToolResult(ctx, threadID, turnID, tc, false, "", "todos: empty content")
			return true
		}
		if !validTodoStatus(t.Status) {
			_ = r.recordToolResult(ctx, threadID, turnID, tc, false, "", "todos["+itoa(i)+"]: bad status "+t.Status)
			return true
		}
	}
	cp := append([]TodoItem(nil), args.Todos...)
	r.todoMu.Lock()
	if r.todos == nil {
		r.todos = map[string][]TodoItem{}
	}
	r.todos[threadID] = cp
	r.todoMu.Unlock()
	_ = r.recordToolResult(ctx, threadID, turnID, tc, true, summarizeTodos(cp), "")
	return true
}

// handleSkill serves skill locally: it reads <root>/<id>/SKILL.md into the
// turn (opencode skill-tool baseline) and marks skill_used for compaction.
func (r *Runtime) handleSkill(ctx context.Context, threadID string, turnID *string, tc provider.ToolCallFrag) bool {
	if tc.Name != skillName {
		return false
	}
	var args struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(tc.ArgsJSON), &args); err != nil {
		_ = r.recordToolResult(ctx, threadID, turnID, tc, false, "", "bad args: "+err.Error())
		return true
	}
	id := strings.TrimSpace(args.ID)
	if id == "" || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		_ = r.recordToolResult(ctx, threadID, turnID, tc, false, "", "unknown skill: "+args.ID)
		return true
	}
	for _, root := range r.SkillRoots {
		cand := filepath.Join(root, id, "SKILL.md")
		rel, err := filepath.Rel(root, cand)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		b, err := os.ReadFile(cand)
		if err != nil {
			continue
		}
		if len(b) > 64*1024 {
			b = b[:64*1024]
		}
		text := "skill " + id + " (" + cand + "):\n" + string(b)
		_ = r.recordToolResult(ctx, threadID, turnID, tc, true, text, "")
		r.recordSkillUsed(ctx, threadID, turnID, id, cand)
		return true
	}
	_ = r.recordToolResult(ctx, threadID, turnID, tc, false, "", "unknown skill: "+id)
	return true
}

// recordSkillUsed marks skill_used (Plan 10 §5) for explicit skill loads.
func (r *Runtime) recordSkillUsed(ctx context.Context, threadID string, turnID *string, name, path string) {
	it := domain.Item{
		ID: string(domain.NewID()), ThreadID: threadID, TurnID: turnID,
		Kind: domain.KindSkillUsed, Origin: domain.OriginSkill, ModelRole: domain.RoleNone,
		Vis: int(domain.VisUI), Status: "completed",
		Payload:   map[string]any{"skill": name, "path": path},
		CreatedAt: time.Now().UTC().UnixMilli(),
	}
	if saved, err := r.st.AppendItem(ctx, it); err == nil {
		r.emit(threadID, "item/completed", map[string]any{"thread": threadID, "item": saved})
	}
}

type subagentArgs struct {
	Description string `json:"description"`
	Prompt      string `json:"prompt"`
	Model       string `json:"model"`
	SessionID   string `json:"sessionID"`
}

// runSubagent executes one synchronous child turn and reports its result as
// the parent tool result. Depth is capped at maxSubagentDepth.
func (r *Runtime) runSubagent(ctx context.Context, threadID string, turnID *string, tc provider.ToolCallFrag, providerID, model string) error {
	var a subagentArgs
	_ = json.Unmarshal([]byte(tc.ArgsJSON), &a)
	prompt := strings.TrimSpace(a.Prompt)
	if prompt == "" {
		return r.recordToolResult(ctx, threadID, turnID, tc, false, "", "prompt required")
	}
	depth := subDepthFrom(ctx)
	if depth >= maxSubagentDepth {
		return r.recordToolResult(ctx, threadID, turnID, tc, false, "", "Subagent depth limit reached (1)")
	}
	if m := strings.TrimSpace(a.Model); m != "" {
		if i := strings.LastIndex(m, "/"); i > 0 {
			providerID, model = m[:i], m[i+1:]
		} else {
			model = m
		}
	}
	childID := strings.TrimSpace(a.SessionID)
	if childID != "" {
		th, err := r.st.GetThread(ctx, childID)
		if err != nil {
			return r.recordToolResult(ctx, threadID, turnID, tc, false, "", "subagent session not found: "+childID)
		}
		if th.ParentThreadID == nil || *th.ParentThreadID != threadID {
			return r.recordToolResult(ctx, threadID, turnID, tc, false, "", "session "+childID+" is not a child of the current session")
		}
	} else {
		parent, err := r.st.GetThread(ctx, threadID)
		if err != nil {
			return r.recordToolResult(ctx, threadID, turnID, tc, false, "", "parent thread not found")
		}
		title := strings.TrimSpace(a.Description)
		if title == "" {
			title = "subagent"
		}
		if tr := []rune(title); len(tr) > 80 {
			title = string(tr[:80])
		}
		childID = string(domain.NewID())
		now := time.Now().UTC().UnixMilli()
		if err := r.st.CreateThread(ctx, domain.Thread{
			ID: childID, ProjectID: parent.ProjectID, Title: title,
			ParentThreadID: &threadID, MemoryMode: parent.MemoryMode,
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return r.recordToolResult(ctx, threadID, turnID, tc, false, "", "create child: "+err.Error())
		}
	}
	childCtx, cancel := context.WithTimeout(withSubDepth(ctx, depth+1), maxSubagentWall)
	defer cancel()
	if _, err := r.StartTurn(childCtx, childID, prompt, StartOpts{ProviderID: providerID, Model: model}); err != nil {
		if childCtx.Err() != nil {
			return r.recordToolResult(ctx, threadID, turnID, tc, false, "", "subagent timed out")
		}
		return r.recordToolResult(ctx, threadID, turnID, tc, false, "", "subagent failed: "+err.Error())
	}
	summary := r.summarizeChild(ctx, childID)
	return r.recordToolResult(ctx, threadID, turnID, tc, true, "subagent "+childID+" finished:\n"+summary, "")
}

// summarizeChild extracts the child's last assistant text (bounded) for the
// parent tool result.
func (r *Runtime) summarizeChild(ctx context.Context, childID string) string {
	items, err := r.st.ListItems(ctx, childID, 0, 4000)
	if err != nil {
		return "(no output)"
	}
	text := ""
	nTools := 0
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		switch it.Kind {
		case domain.KindAssistantMessage:
			if text == "" {
				text, _ = it.Payload["text"].(string)
			}
		case domain.KindToolResult:
			nTools++
		}
	}
	if text == "" {
		if nTools > 0 {
			return "(no text; " + itoa(nTools) + " tool results)"
		}
		return "(no output)"
	}
	if r := []rune(text); len(r) > 8000 {
		text = string(r[:8000]) + "\n...[truncated]"
	}
	return text
}

// LoadProjectContext assembles pi-style project instructions: the global
// <home>/AGENTS.md, every ancestor's AGENTS.md (root first), then the project
// AGENTS.md, CLAUDE.md and .nekomata/AGENTS.md. Missing files are skipped;
// output is capped at maxContextFiles bytes.
func LoadProjectContext(home, projectRoot string) string {
	var files []string
	seen := map[string]bool{}
	add := func(p string) {
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		if b, err := os.ReadFile(p); err == nil && len(bytesTrim(b)) > 0 {
			files = append(files, wrapInstructions(p, b))
		}
	}
	add(filepath.Join(home, "AGENTS.md"))
	abs, err := filepath.Abs(projectRoot)
	if err == nil {
		var chain []string
		for cur := abs; ; cur = filepath.Dir(cur) {
			chain = append(chain, filepath.Join(cur, "AGENTS.md"))
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
		}
		for i := len(chain) - 1; i >= 0; i-- {
			add(chain[i])
		}
		add(filepath.Join(abs, "CLAUDE.md"))
		add(filepath.Join(abs, ".nekomata", "AGENTS.md"))
	}
	out := strings.Join(files, "\n\n")
	if len(out) > maxContextFiles {
		out = out[:maxContextFiles] + "\n...[truncated]"
	}
	return out
}

func bytesTrim(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func wrapInstructions(path string, b []byte) string {
	if len(b) > maxContextFiles {
		b = b[:maxContextFiles]
	}
	return `<project_instructions path="` + path + `">` + "\n" + strings.TrimSpace(string(b)) + "\n" + `</project_instructions>`
}
