package agent

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"nekomata/internal/provider"
	"nekomata/internal/tool"
)

// Synthetic meta tools for P2 staged loading (Plan 07 §4). They are only
// advertised when the catalog exceeds tool.BudgetTokens.
const (
	toolSearchName = "tool_search"
	toolExpandName = "tool_expand"
)

func toolSearchDef() provider.ToolDef {
	return provider.ToolDef{
		Name:        toolSearchName,
		Description: "Search the full tool catalog by keyword; returns matching name+description entries. Use tool_expand to fetch a schema.",
		SchemaJSON:  `{"type":"object","properties":{"query":{"type":"string"},"limit":{"type":"integer"}},"required":["query"]}`,
	}
}

func toolExpandDef() provider.ToolDef {
	return provider.ToolDef{
		Name:        toolExpandName,
		Description: "Fetch the full JSON schema for one staged tool by name.",
		SchemaJSON:  `{"type":"object","properties":{"name":{"type":"string"}},"required":["name"]}`,
	}
}

// buildModelTools maps the registry catalog to provider wire tools. When the
// catalog fits the budget the full schemas are sent; otherwise schemas are
// stripped (except already-expanded tools) and the synthetic search/expand
// tools are appended. The second return reports whether staging is active.
func buildModelTools(all []tool.Tool, expanded map[string]bool) ([]provider.ToolDef, bool) {
	sorted := tool.SortedCopy(all)
	if !tool.NeedsStaging(sorted) {
		out := make([]provider.ToolDef, 0, len(sorted))
		for _, t := range sorted {
			out = append(out, provider.ToolDef{Name: t.Name, Description: t.Description, SchemaJSON: t.SchemaJSON})
		}
		return out, false
	}
	staged := tool.StagedForModel(sorted, expanded)
	out := make([]provider.ToolDef, 0, len(staged)+2)
	for _, t := range staged {
		out = append(out, provider.ToolDef{Name: t.Name, Description: t.Description, SchemaJSON: t.SchemaJSON})
	}
	return append(out, toolSearchDef(), toolExpandDef()), true
}

// handleStagedMetaCall serves tool_search/tool_expand locally (read-only, no
// approval). It records the tool result and reports handled==true. On
// tool_expand success the tool name is added to expanded so the next model
// request carries its full schema.
func (r *Runtime) handleStagedMetaCall(ctx context.Context, threadID string, turnID *string, tc provider.ToolCallFrag, expanded map[string]bool) (handled bool) {
	switch tc.Name {
	case toolSearchName:
		var args struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
		}
		_ = json.Unmarshal([]byte(tc.ArgsJSON), &args)
		var all []tool.Tool
		if r.tools != nil {
			all = r.tools.List()
		}
		hits := tool.Search(all, args.Query, args.Limit)
		lines := make([]string, 0, len(hits))
		for _, h := range hits {
			lines = append(lines, h.Name+": "+h.Description)
		}
		text := strings.Join(lines, "\n")
		if text == "" {
			text = "no matching tools"
		} else {
			text += "\n\nUse tool_expand to fetch a schema."
		}
		_ = r.recordToolResult(ctx, threadID, turnID, tc, true, text, "")
		return true
	case toolExpandName:
		var args struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal([]byte(tc.ArgsJSON), &args)
		name := strings.TrimSpace(args.Name)
		if r.tools != nil {
			if t, ok := r.tools.Get(name); ok {
				if expanded != nil {
					expanded[name] = true
				}
				text := t.SchemaJSON
				if text == "" {
					text = "{}"
				}
				_ = r.recordToolResult(ctx, threadID, turnID, tc, true, t.Name+": "+t.Description+"\nschema: "+text, "")
				return true
			}
		}
		// Suggest close names to recover from typos.
		var names []string
		if r.tools != nil {
			for _, t := range r.tools.List() {
				names = append(names, t.Name)
			}
		}
		sort.Strings(names)
		_ = r.recordToolResult(ctx, threadID, turnID, tc, false, "", "unknown tool: "+name)
		return true
	default:
		return false
	}
}
