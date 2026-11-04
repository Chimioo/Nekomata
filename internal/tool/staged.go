package tool

import (
	"sort"
	"strings"
)

// Staged loading budget (Plan 07 §4): when the full tool catalog exceeds
// BudgetTokens, only name+description are sent plus the tool_search and
// tool_expand meta tools; schemas are fetched on demand.
const BudgetTokens = 12000

// EstimateSize mirrors ctxeng.EstimateTokens (ceil(runes/4)) over the wire
// text of one tool. It is duplicated here to preserve the Plan 00 §2
// dependency rule (tool depends on domain only, never on ctxeng/provider).
func EstimateSize(t Tool) int {
	n := len([]rune(t.Name + t.Description + t.SchemaJSON))
	return (n + 3) / 4
}

// TotalTokens sums EstimateSize over the catalog.
func TotalTokens(tools []Tool) int {
	total := 0
	for _, t := range tools {
		total += EstimateSize(t)
	}
	return total
}

// NeedsStaging reports whether the catalog exceeds the P2 budget.
func NeedsStaging(tools []Tool) bool {
	return TotalTokens(tools) > BudgetTokens
}

// StagedForModel returns a deterministic (name-sorted) view of the catalog
// for the model: tools whose names are in expanded keep their full schema,
// all others are stripped to name+description only (SchemaJSON == "").
// Callers append the synthetic tool_search/tool_expand definitions.
func StagedForModel(tools []Tool, expanded map[string]bool) []Tool {
	out := make([]Tool, 0, len(tools))
	for _, t := range tools {
		cp := t
		if !expanded[t.Name] {
			cp.SchemaJSON = ""
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// SortedCopy returns the catalog sorted by name (deterministic wire order).
func SortedCopy(tools []Tool) []Tool {
	out := append([]Tool(nil), tools...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Search ranks tools by a case-insensitive substring match of query against
// name+description. Name hits rank before description-only hits; ties break
// by name. An empty query returns the name-sorted head. Limit <= 0 defaults
// to 10.
func Search(tools []Tool, query string, limit int) []Tool {
	if limit <= 0 {
		limit = 10
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		sorted := SortedCopy(tools)
		if len(sorted) > limit {
			sorted = sorted[:limit]
		}
		return sorted
	}
	type hit struct {
		t       Tool
		nameHit bool
	}
	var hits []hit
	for _, t := range tools {
		name := strings.ToLower(t.Name)
		desc := strings.ToLower(t.Description)
		if strings.Contains(name, q) {
			hits = append(hits, hit{t, true})
		} else if strings.Contains(desc, q) {
			hits = append(hits, hit{t, false})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].nameHit != hits[j].nameHit {
			return hits[i].nameHit && !hits[j].nameHit
		}
		return hits[i].t.Name < hits[j].t.Name
	})
	out := make([]Tool, 0, len(hits))
	for i, h := range hits {
		if i >= limit {
			break
		}
		out = append(out, h.t)
	}
	return out
}
