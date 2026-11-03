package memory

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"nekomata/internal/domain"
)

// Scope rules (Plan 12 S2).
type Scope string

const (
	ScopeSession Scope = "session"
	ScopeProject Scope = "project"
	ScopeGlobal  Scope = "global"
)

// Entry is one atomic fact.
type Entry struct {
	ID        string
	Scope     Scope
	ScopeID   string // project/thread id; empty for global
	Kind      string // fact|preference|decision|todo|reference
	Content   string
	Tags      []string
	Status    string // active|inbox|archived|superseded
	Pinned    bool
	UseCount  int
	CreatedAt int64
	UpdatedAt int64
	LastUsed  int64
}

var secretPat = regexp.MustCompile(`(?i)(api[_-]?key|token|secret|passwd|password)\s*[:=]\s*\S+|-----BEGIN [A-Z ]*PRIVATE KEY-----`)

// Service is the M2 in-memory memory service (SQLite FTS migration in M3).
type Service struct {
	mu      sync.Mutex
	entries map[string]*Entry
	// WriteMode per scope: auto|review|off (global default review).
	WriteMode map[Scope]string
	Enabled   bool
}

func NewService() *Service {
	return &Service{
		entries: map[string]*Entry{},
		WriteMode: map[Scope]string{ScopeSession: "auto", ScopeProject: "auto", ScopeGlobal: "review"},
		Enabled: true,
	}
}

func nowMs() int64 { return time.Now().UTC().UnixMilli() }

// Write validates scope isolation + secret scan + dedup-merge (Plan 12 S5).
func (s *Service) Write(scope Scope, scopeID, kind, content string) (*Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.Enabled {
		return nil, fmt.Errorf("memory disabled")
	}
	if scope == ScopeGlobal && scopeID != "" {
		return nil, fmt.Errorf("global scope_id must be empty")
	}
	if scope != ScopeGlobal && scopeID == "" {
		return nil, fmt.Errorf("scope_id required")
	}
	if secretPat.MatchString(content) {
		return nil, fmt.Errorf("secret detected: write denied")
	}
	norm := normalize(content)
	for _, e := range s.entries {
		if e.Scope != scope || e.ScopeID != scopeID {
			continue
		}
		if e.Status != "active" && e.Status != "inbox" {
			continue
		}
		if levenshtein(norm, normalize(e.Content)) < 0.2 {
			// merge: keep existing, bump usage
			e.UseCount++
			e.UpdatedAt = nowMs()
			return e, nil
		}
	}
	mode := s.WriteMode[scope]
	status := "active"
	if mode == "review" {
		status = "inbox"
	} else if mode == "off" {
		return nil, fmt.Errorf("write off for scope %s", scope)
	}
	e := &Entry{
		ID: string(domain.NewID()), Scope: scope, ScopeID: scopeID,
		Kind: kind, Content: content, Status: status,
		CreatedAt: nowMs(), UpdatedAt: nowMs(),
	}
	s.entries[e.ID] = e
	return e, nil
}

// Search is scope-isolated FTS-ish retrieval with normalized scoring (Plan 12 S4).
func (s *Service) Search(scope Scope, scopeID, query string, limit int) []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > 20 {
		limit = 5
	}
	q := strings.ToLower(query)
	type scored struct {
		e Entry
		s float64
	}
	var out []scored
	var maxUse int
	for _, e := range s.entries {
		if e.UseCount > maxUse {
			maxUse = e.UseCount
		}
	}
	now := nowMs()
	for _, e := range s.entries {
		if e.Scope != scope || e.ScopeID != scopeID {
			continue // isolation: A never reads B (Plan 12 S2)
		}
		if e.Status != "active" && e.Status != "inbox" {
			continue
		}
		c := strings.ToLower(e.Content)
		if !strings.Contains(c, q) && q != "" {
			continue
		}
		fts := 1.0
		if q != "" {
			fts = float64(strings.Count(c, q)) / float64(len(c)/50+1)
			if fts > 1 {
				fts = 1
			}
		}
		recency := 1.0
		if dt := now - e.LastUsed; e.LastUsed > 0 && dt > 0 {
			days := float64(dt) / 86400000.0
			rec := 1.0
			if days > 0 {
				// exp(-dt/30d)
				rec = 1.0
				for d := 0.0; d < days; d += 30.0 {
					rec *= 0.3679
				}
			}
			recency = rec
		}
		freq := 0.0
		if maxUse > 0 {
			freq = float64(e.UseCount) / float64(maxUse)
		}
		score := fts*0.7 + recency*0.2 + freq*0.1
		if e.Pinned {
			score += 1000 // pinned always injected
		}
		out = append(out, scored{*e, score})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].s > out[j].s })
	res := make([]Entry, 0, limit)
	for i := 0; i < len(out) && i < limit; i++ {
		res = append(res, out[i].e)
	}
	return res
}

// Touch records a recall (recency/frequency signals).
func (s *Service) Touch(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[id]; ok {
		e.UseCount++
		e.LastUsed = nowMs()
	}
}

// SweepArchives archives entries older than threshold unless pinned (Plan 12 S6).
func (s *Service) SweepArchives(olderThanDays int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	cutoff := nowMs() - int64(olderThanDays)*86400000
	for _, e := range s.entries {
		if e.Pinned || e.Status != "active" {
			continue
		}
		if e.LastUsed < cutoff && e.CreatedAt < cutoff {
			e.Status = "archived"
			n++
		}
	}
	return n
}

func normalize(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		if (r >= 97 && r <= 122) || (r >= 48 && r <= 57) || r == 32 {
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// levenshtein returns normalized distance lev/max_len.
func levenshtein(a, b string) float64 {
	ar, br := []rune(a), []rune(b)
	if len(ar) == 0 && len(br) == 0 {
		return 0
	}
	if len(ar) == 0 || len(br) == 0 {
		return 1
	}
	prev := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		cur := make([]int, len(br)+1)
		cur[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 0
			if ar[i-1] != br[j-1] {
				cost = 1
			}
			cur[j] = min3(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	m := len(ar)
	if len(br) > m {
		m = len(br)
	}
	return float64(prev[len(br)]) / float64(m)
}

func min3(a, b, c int) int {
	if a < b {
		if a < c {
			return a
		}
		return c
	}
	if b < c {
		return b
	}
	return c
}
