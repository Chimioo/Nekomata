package memory

import (
	"context"
	"fmt"
	"sort"

	"nekomata/internal/store"
)

// TidyReport summarizes one offline整理 run (Plan 12 §6).
type TidyReport struct {
	Scanned  int `json:"scanned"`
	Merged   int `json:"merged"`
	Archived int `json:"archived"`
}

// Tidy runs the opt-in offline整理: batch near-duplicate merge
// (lev/max_len < 0.2, same rule as the write path) followed by the decay
// sweep. Pinned entries are exempt from both. Duplicates are superseded,
// never physically deleted (explicit user delete only, Plan 12 §6).
func (s *Service) Tidy(ctx context.Context) (TidyReport, error) {
	if !s.TidyEnabled {
		return TidyReport{}, fmt.Errorf("memory tidy disabled (opt-in)")
	}
	if err := ctx.Err(); err != nil {
		return TidyReport{}, err
	}
	merged := s.tidyMerge(ctx)
	archived := s.SweepArchives(0)
	// Post-run live + transitions == pre-run live total.
	scanned := merged + archived + s.liveCount(ctx)
	return TidyReport{Scanned: scanned, Merged: merged, Archived: archived}, nil
}

func (s *Service) liveCount(ctx context.Context) int {
	if s.backend != nil {
		list, _ := s.backend.ListMemories(ctx, "", "", 5000)
		n := 0
		for _, m := range list {
			if m.Status == "active" || m.Status == "inbox" {
				n++
			}
		}
		return n
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, e := range s.entries {
		if e.Status == "active" || e.Status == "inbox" {
			n++
		}
	}
	return n
}

// tidyMerge merges near-duplicate live entries within the same
// (scope, scopeID) group and returns the number of losers superseded.
// Winner = earliest CreatedAt (tie-break ID) for determinism; UseCount is
// summed, tags unioned, LastUsed/UpdatedAt take the max.
func (s *Service) tidyMerge(ctx context.Context) int {
	if s.backend != nil {
		return s.tidyMergeBackend(ctx)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	groups := map[string][]*Entry{}
	for _, e := range s.entries {
		if e.Status != "active" && e.Status != "inbox" {
			continue
		}
		if e.Pinned {
			continue
		}
		k := string(e.Scope) + "\x00" + e.ScopeID
		groups[k] = append(groups[k], e)
	}
	merged := 0
	for _, g := range groups {
		sort.Slice(g, func(i, j int) bool {
			if g[i].CreatedAt != g[j].CreatedAt {
				return g[i].CreatedAt < g[j].CreatedAt
			}
			return g[i].ID < g[j].ID
		})
		superseded := map[string]bool{}
		for i := 0; i < len(g); i++ {
			if superseded[g[i].ID] {
				continue
			}
			for j := i + 1; j < len(g); j++ {
				if superseded[g[j].ID] || ctx.Err() != nil {
					continue
				}
				if levenshtein(normalize(g[i].Content), normalize(g[j].Content)) < 0.2 {
					w, l := g[i], g[j]
					w.UseCount += l.UseCount
					w.Tags = unionTags(w.Tags, l.Tags)
					if l.UpdatedAt > w.UpdatedAt {
						w.UpdatedAt = l.UpdatedAt
					}
					if l.LastUsed > w.LastUsed {
						w.LastUsed = l.LastUsed
					}
					l.Status = "superseded"
					l.Supersedes = w.ID
					superseded[l.ID] = true
					merged++
				}
			}
		}
	}
	return merged
}

func (s *Service) tidyMergeBackend(ctx context.Context) int {
	list, err := s.backend.ListMemories(ctx, "", "", 5000)
	if err != nil {
		return 0
	}
	groups := map[string][]store.MemoryEntry{}
	for _, m := range list {
		if m.Status != "active" && m.Status != "inbox" {
			continue
		}
		if m.Pinned {
			continue
		}
		sid := ""
		if m.ScopeID != nil {
			sid = *m.ScopeID
		}
		k := m.Scope + "\x00" + sid
		groups[k] = append(groups[k], m)
	}
	merged := 0
	for _, g := range groups {
		sort.Slice(g, func(i, j int) bool {
			if g[i].CreatedAt != g[j].CreatedAt {
				return g[i].CreatedAt < g[j].CreatedAt
			}
			return g[i].ID < g[j].ID
		})
		dead := map[string]bool{}
		// Track accumulated winner state for chained merges within this run.
		useAcc := map[string]int{}
		for i := 0; i < len(g); i++ {
			if dead[g[i].ID] {
				continue
			}
			for j := i + 1; j < len(g); j++ {
				if dead[g[j].ID] || ctx.Err() != nil {
					continue
				}
				if levenshtein(normalize(g[i].Content), normalize(g[j].Content)) < 0.2 {
					winner, loser := g[i], g[j]
					wid, lid := winner.ID, loser.ID
					base := winner.UseCount
					if v, ok := useAcc[wid]; ok {
						base = v
					}
					newUse := base + loser.UseCount
					tags := unionTags(winner.Tags, loser.Tags)
					var lastUsed *int64
					switch {
					case winner.LastUsedAt != nil && loser.LastUsedAt != nil:
						v := *winner.LastUsedAt
						if *loser.LastUsedAt > v {
							v = *loser.LastUsedAt
						}
						lastUsed = &v
					case winner.LastUsedAt != nil:
						v := *winner.LastUsedAt
						lastUsed = &v
					case loser.LastUsedAt != nil:
						v := *loser.LastUsedAt
						lastUsed = &v
					}
					_ = s.backend.UpdateMemory(ctx, wid, func(m *store.MemoryEntry) error {
						m.UseCount = newUse
						m.Tags = tags
						m.LastUsedAt = lastUsed
						return nil
					})
					_ = s.backend.UpdateMemory(ctx, lid, func(m *store.MemoryEntry) error {
						m.Status = "superseded"
						v := wid
						m.Supersedes = &v
						return nil
					})
					dead[lid] = true
					useAcc[wid] = newUse
					merged++
				}
			}
		}
	}
	return merged
}

func unionTags(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range append(append([]string(nil), a...), b...) {
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}
