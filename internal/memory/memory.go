package memory

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"nekomata/internal/domain"
	"nekomata/internal/store"
)

// Scope rules (Plan 12 §2).
type Scope string

const (
	ScopeSession Scope = "session"
	ScopeProject Scope = "project"
	ScopeGlobal  Scope = "global"
)

// Entry is one atomic fact.
type Entry struct {
	ID         string
	Scope      Scope
	ScopeID    string // project/thread id; empty for global
	Kind       string // fact|preference|decision|todo|reference
	Content    string
	Tags       []string
	Status     string // active|inbox|archived|superseded
	Pinned     bool
	UseCount   int
	CreatedAt  int64
	UpdatedAt  int64
	LastUsed   int64
	Supersedes string
	Source     map[string]any
}

// ScopeCfg is the per-scope read/write switch (Plan 12 §2).
type ScopeCfg struct {
	Read      bool
	WriteMode string // auto|review|off
}

var secretPat = regexp.MustCompile(`(?i)(api[_-]?key|token|secret|passwd|password)\s*[:=]\s*\S+|-----BEGIN [A-Z ]*PRIVATE KEY-----`)

// Backend is the persistence subset memory needs (store.Store satisfies it).
type Backend interface {
	PutMemory(ctx context.Context, m store.MemoryEntry) (store.MemoryEntry, error)
	ListMemories(ctx context.Context, scope, scopeID string, limit int) ([]store.MemoryEntry, error)
	UpdateMemory(ctx context.Context, id string, mut func(*store.MemoryEntry) error) error
	DeleteMemory(ctx context.Context, id string) error
	SearchMemories(ctx context.Context, scope, scopeID, query string, limit int) ([]store.MemoryEntry, error)
}

// Service owns memory writes/reads, scope isolation, dedup and decay.
// It works in-memory (NewService) or on the Store backend (NewStoreService).
type Service struct {
	mu      sync.Mutex
	entries map[string]*Entry
	backend Backend

	Enabled            bool
	Scopes             map[Scope]ScopeCfg
	TopK               int
	InjectBudgetTokens int
	ArchivedAfterDays  int
	MinUseCount        int
	// TidyEnabled gates the offline batch整理 (Plan 12 §6): idle-time batch
	// dedup + decay sweep. Default false; users must opt in. Automatic
	// background runs are intentionally absent (no Actor-external goroutine
	// writes, see Plan 05 §5.1 single-writer rule).
	TidyEnabled bool
	// PreWrite runs the memory_write hook path; a non-nil error rejects the write.
	PreWrite func(ctx context.Context, scope Scope, scopeID, kind, content string) error
}

func defaultScopes() map[Scope]ScopeCfg {
	return map[Scope]ScopeCfg{
		ScopeSession: {Read: true, WriteMode: "auto"},
		ScopeProject: {Read: true, WriteMode: "auto"},
		ScopeGlobal:  {Read: true, WriteMode: "review"},
	}
}

func NewService() *Service {
	return &Service{
		entries: map[string]*Entry{}, Enabled: true, Scopes: defaultScopes(),
		TopK: 5, InjectBudgetTokens: 1500, ArchivedAfterDays: 90,
	}
}

func NewStoreService(b Backend) *Service {
	return &Service{backend: b, Enabled: true, Scopes: defaultScopes(), TopK: 5, InjectBudgetTokens: 1500, ArchivedAfterDays: 90}
}

// SetEnabled flips the master switch live (settings toggle via config
// hot-reload in cmd/nekomata; boot applies cfg.Memory.Enabled directly).
// All guards below read it under lock.
func (s *Service) SetEnabled(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Enabled = v
}

func (s *Service) enabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Enabled
}

func nowMs() int64 { return time.Now().UTC().UnixMilli() }

func (s *Service) scopeCfg(sc Scope) ScopeCfg {
	if c, ok := s.Scopes[sc]; ok {
		return c
	}
	return ScopeCfg{Read: true, WriteMode: "auto"}
}

// Write validates scope isolation + secret scan + dedup-merge (Plan 12 §5).
func (s *Service) Write(scope Scope, scopeID, kind, content string) (*Entry, error) {
	return s.WriteContext(context.Background(), scope, scopeID, kind, content)
}

func (s *Service) WriteContext(ctx context.Context, scope Scope, scopeID, kind, content string) (*Entry, error) {
	if !s.enabled() {
		return nil, fmt.Errorf("memory disabled")
	}
	if scope == ScopeGlobal && scopeID != "" {
		return nil, fmt.Errorf("global scope_id must be empty")
	}
	if scope != ScopeGlobal && scopeID == "" {
		return nil, fmt.Errorf("scope_id required")
	}
	cfg := s.scopeCfg(scope)
	if cfg.WriteMode == "off" {
		return nil, fmt.Errorf("write off for scope %s", scope)
	}
	if s.PreWrite != nil {
		if err := s.PreWrite(ctx, scope, scopeID, kind, content); err != nil {
			return nil, err
		}
	}
	if secretPat.MatchString(content) {
		return nil, fmt.Errorf("secret detected: write denied")
	}
	if kind == "" {
		kind = "fact"
	}
	norm := normalize(content)
	status := "active"
	if cfg.WriteMode == "review" {
		status = "inbox"
	}

	if s.backend != nil {
		existing, _ := s.backend.ListMemories(ctx, string(scope), scopeID, 50)
		for _, e := range existing {
			if e.Status != "active" && e.Status != "inbox" {
				continue
			}
			if levenshtein(norm, normalize(e.Content)) < 0.2 {
				id := e.ID
				_ = s.backend.UpdateMemory(ctx, id, func(m *store.MemoryEntry) error {
					m.UseCount++
					m.UpdatedAt = nowMs()
					return nil
				})
				e.UseCount++
				cp := fromStore(e)
				return &cp, nil
			}
		}
		var sid *string
		if scope != ScopeGlobal {
			v := scopeID
			sid = &v
		}
		m, err := s.backend.PutMemory(ctx, store.MemoryEntry{
			Scope: string(scope), ScopeID: sid, Kind: kind, Content: content,
			Status: status, CreatedAt: nowMs(), UpdatedAt: nowMs(),
		})
		if err != nil {
			return nil, err
		}
		cp := fromStore(m)
		return &cp, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.entries {
		if e.Scope != scope || e.ScopeID != scopeID {
			continue
		}
		if e.Status != "active" && e.Status != "inbox" {
			continue
		}
		if levenshtein(norm, normalize(e.Content)) < 0.2 {
			e.UseCount++
			e.UpdatedAt = nowMs()
			cp := copyEntry(e)
			return &cp, nil
		}
	}
	e := &Entry{
		ID: string(domain.NewID()), Scope: scope, ScopeID: scopeID,
		Kind: kind, Content: content, Status: status,
		CreatedAt: nowMs(), UpdatedAt: nowMs(),
	}
	s.entries[e.ID] = e
	cp := copyEntry(e)
	return &cp, nil
}

// Search is scope-isolated retrieval with normalized scoring (Plan 12 §4).
func (s *Service) Search(scope Scope, scopeID, query string, limit int) []Entry {
	out, _ := s.SearchContext(context.Background(), scope, scopeID, query, limit)
	return out
}

func (s *Service) SearchContext(ctx context.Context, scope Scope, scopeID, query string, limit int) ([]Entry, error) {
	if !s.enabled() || !s.scopeCfg(scope).Read {
		return nil, nil
	}
	if limit <= 0 || limit > 20 {
		limit = 5
	}
	var all []Entry
	if s.backend != nil {
		var list []store.MemoryEntry
		var err error
		if query != "" {
			list, err = s.backend.SearchMemories(ctx, string(scope), scopeID, query, limit*4)
		} else {
			list, err = s.backend.ListMemories(ctx, string(scope), scopeID, limit*4)
		}
		if err != nil {
			return nil, err
		}
		for _, m := range list {
			if m.Status != "active" && m.Status != "inbox" {
				continue
			}
			all = append(all, fromStore(m))
		}
	} else {
		s.mu.Lock()
		for _, e := range s.entries {
			if e.Scope != scope || e.ScopeID != scopeID {
				continue // isolation: A never reads B (Plan 12 §2)
			}
			if e.Status != "active" && e.Status != "inbox" {
				continue
			}
			all = append(all, *e)
		}
		s.mu.Unlock()
	}
	q := strings.ToLower(query)
	now := nowMs()
	maxUse := 0
	for _, e := range all {
		if e.UseCount > maxUse {
			maxUse = e.UseCount
		}
	}
	type scored struct {
		e Entry
		s float64
	}
	var ranked []scored
	for _, e := range all {
		c := strings.ToLower(e.Content)
		if q != "" && !strings.Contains(c, q) {
			// For backend FTS the fetch already filtered; still allow substring miss.
			if s.backend == nil {
				continue
			}
		}
		fts := 1.0
		if q != "" {
			fts = float64(strings.Count(c, q)) / float64(len(c)/50+1)
			if fts > 1 {
				fts = 1
			}
		}
		last := e.LastUsed
		if last == 0 {
			last = e.UpdatedAt
		}
		days := float64(now-last) / 86400000.0
		recency := expNeg(days / 30.0)
		freq := 0.0
		if maxUse > 0 {
			freq = float64(e.UseCount) / float64(maxUse)
		}
		score := fts*0.7 + recency*0.2 + freq*0.1
		if e.Pinned {
			score += 1000
		}
		ranked = append(ranked, scored{e, score})
	}
	sort.Slice(ranked, func(i, j int) bool { return ranked[i].s > ranked[j].s })
	res := make([]Entry, 0, limit)
	for i := 0; i < len(ranked) && i < limit; i++ {
		res = append(res, ranked[i].e)
	}
	return res, nil
}

// Inject builds the first-Turn memory fragment within the token budget
// (Plan 12 §4). It returns the rendered text and the memory IDs used.
func (s *Service) Inject(ctx context.Context, projectID, threadID, query string) (string, []string, error) {
	if !s.enabled() {
		return "", nil, nil
	}
	var picked []Entry
	seen := map[string]bool{}
	add := func(list []Entry) {
		for _, e := range list {
			if seen[e.ID] {
				continue
			}
			seen[e.ID] = true
			picked = append(picked, e)
		}
	}
	// pinned first, then query-relevant entries per scope.
	for _, sc := range []struct {
		scope Scope
		id    string
	}{
		{ScopeGlobal, ""},
		{ScopeProject, projectID},
		{ScopeSession, threadID},
	} {
		if !s.scopeCfg(sc.scope).Read {
			continue
		}
		pinned, _ := s.SearchContext(ctx, sc.scope, sc.id, "", 50)
		var pins []Entry
		for _, e := range pinned {
			if e.Pinned {
				pins = append(pins, e)
			}
		}
		add(pins)
		relevant, _ := s.SearchContext(ctx, sc.scope, sc.id, query, s.TopK)
		add(relevant)
	}
	var b strings.Builder
	ids := make([]string, 0, len(picked))
	tokens := 0
	for _, e := range picked {
		line := "- [" + string(e.Scope) + "] " + e.Content
		t := estimateTokens(line)
		if tokens+t > s.InjectBudgetTokens {
			break
		}
		b.WriteString(line)
		b.WriteByte('\n')
		tokens += t
		ids = append(ids, e.ID)
		s.Touch(e.ID)
	}
	return strings.TrimSuffix(b.String(), "\n"), ids, nil
}

// Touch records a recall (recency/frequency signals).
func (s *Service) Touch(id string) {
	if s.backend != nil {
		_ = s.backend.UpdateMemory(context.Background(), id, func(m *store.MemoryEntry) error {
			m.UseCount++
			now := nowMs()
			m.LastUsedAt = &now
			return nil
		})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[id]; ok {
		e.UseCount++
		e.LastUsed = nowMs()
	}
}

// SweepArchives archives entries older than threshold unless pinned (Plan 12 §6).
func (s *Service) SweepArchives(olderThanDays int) int {
	if olderThanDays <= 0 {
		olderThanDays = s.ArchivedAfterDays
	}
	cutoff := nowMs() - int64(olderThanDays)*86400000
	n := 0
	if s.backend != nil {
		for _, sc := range []struct {
			scope Scope
			id    string
		}{{ScopeGlobal, ""}, {ScopeProject, ""}, {ScopeSession, ""}} {
			list, _ := s.backend.ListMemories(context.Background(), string(sc.scope), sc.id, 1000)
			for _, m := range list {
				if m.Pinned || m.Status != "active" {
					continue
				}
				last := m.UpdatedAt
				if m.LastUsedAt != nil {
					last = *m.LastUsedAt
				}
				if last < cutoff && !(s.MinUseCount > 0 && m.UseCount >= s.MinUseCount) {
					id := m.ID
					if err := s.backend.UpdateMemory(context.Background(), id, func(x *store.MemoryEntry) error {
						x.Status = "archived"
						return nil
					}); err == nil {
						n++
					}
				}
			}
		}
		return n
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.entries {
		if e.Pinned || e.Status != "active" {
			continue
		}
		last := e.LastUsed
		if last == 0 {
			last = e.CreatedAt
		}
		if last < cutoff && !(s.MinUseCount > 0 && e.UseCount >= s.MinUseCount) {
			e.Status = "archived"
			n++
		}
	}
	return n
}

// List returns entries in one scope (NMP memory/list).
func (s *Service) List(ctx context.Context, scope Scope, scopeID string, limit int) ([]Entry, error) {
	if !s.enabled() {
		return nil, nil
	}
	if s.backend != nil {
		list, err := s.backend.ListMemories(ctx, string(scope), scopeID, limit)
		if err != nil {
			return nil, err
		}
		out := make([]Entry, 0, len(list))
		for _, m := range list {
			out = append(out, fromStore(m))
		}
		return out, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Entry
	for _, e := range s.entries {
		if e.Scope == scope && e.ScopeID == scopeID {
			out = append(out, copyEntry(e))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Update mutates one entry (review inbox / user edit).
func (s *Service) Update(ctx context.Context, id string, mut func(*Entry)) error {
	if s.backend != nil {
		return s.backend.UpdateMemory(ctx, id, func(m *store.MemoryEntry) error {
			e := fromStore(*m)
			mut(&e)
			*m = toStore(e)
			return nil
		})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[id]
	if !ok {
		return fmt.Errorf("memory not found: %s", id)
	}
	cp := copyEntry(e)
	mut(&cp)
	*e = cp
	e.UpdatedAt = nowMs()
	return nil
}

func (s *Service) Delete(ctx context.Context, id string) error {
	if s.backend != nil {
		return s.backend.DeleteMemory(ctx, id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.entries[id]; !ok {
		return fmt.Errorf("memory not found: %s", id)
	}
	delete(s.entries, id)
	return nil
}

// ToolAccess adapts a scope-bound Service to tool.MemoryAccess.
type ToolAccess struct {
	S       *Service
	Scope   Scope
	ScopeID string
	Threads func(ctx context.Context, query string, limit int) ([]string, error)
}

func (t ToolAccess) WriteMemory(ctx context.Context, kind, content string) (string, error) {
	e, err := t.S.WriteContext(ctx, t.Scope, t.ScopeID, kind, content)
	if err != nil {
		return "", err
	}
	return e.ID, nil
}

func (t ToolAccess) SearchMemory(ctx context.Context, query string, limit int) ([]string, error) {
	list, err := t.S.SearchContext(ctx, t.Scope, t.ScopeID, query, limit)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(list))
	for _, e := range list {
		out = append(out, e.Content)
	}
	return out, nil
}

func (t ToolAccess) SearchThreads(ctx context.Context, query string, limit int) ([]string, error) {
	if t.Threads == nil {
		return nil, nil
	}
	return t.Threads(ctx, query, limit)
}

func fromStore(m store.MemoryEntry) Entry {
	e := Entry{
		ID: m.ID, Scope: Scope(m.Scope), Kind: m.Kind, Content: m.Content,
		Tags: m.Tags, Status: m.Status, Pinned: m.Pinned, UseCount: m.UseCount,
		CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt, Source: m.Source,
	}
	if m.ScopeID != nil {
		e.ScopeID = *m.ScopeID
	}
	if m.LastUsedAt != nil {
		e.LastUsed = *m.LastUsedAt
	}
	if m.Supersedes != nil {
		e.Supersedes = *m.Supersedes
	}
	return e
}

func toStore(e Entry) store.MemoryEntry {
	m := store.MemoryEntry{
		ID: e.ID, Scope: string(e.Scope), Kind: e.Kind, Content: e.Content,
		Tags: e.Tags, Status: e.Status, Pinned: e.Pinned, UseCount: e.UseCount,
		CreatedAt: e.CreatedAt, UpdatedAt: e.UpdatedAt, Source: e.Source,
	}
	if e.Scope != ScopeGlobal {
		v := e.ScopeID
		m.ScopeID = &v
	}
	if e.LastUsed != 0 {
		v := e.LastUsed
		m.LastUsedAt = &v
	}
	if e.Supersedes != "" {
		v := e.Supersedes
		m.Supersedes = &v
	}
	return m
}

func copyEntry(e *Entry) Entry {
	cp := *e
	cp.Tags = append([]string(nil), e.Tags...)
	return cp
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

func estimateTokens(s string) int { return (len([]rune(s)) + 3) / 4 }

// expNeg approximates exp(-x) without importing math for golden determinism.
func expNeg(x float64) float64 {
	if x <= 0 {
		return 1
	}
	// exp(-x) = 1/exp(x); use series for small x, clamp beyond 20.
	if x > 20 {
		return 0
	}
	term := 1.0
	sum := 1.0
	for i := 1; i < 20; i++ {
		term *= x / float64(i)
		sum += term
	}
	return 1 / sum
}
