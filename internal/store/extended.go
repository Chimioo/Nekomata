//go:build nosqlite

package store

import (
	"context"
	"sort"

	"nekomata/internal/errx"
)

func (s *memoryStore) CreateTurn(ctx context.Context, t Turn) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.ID == "" {
		return errx.InvalidConfig("turn.id required")
	}
	if _, ok := s.threads[t.ThreadID]; !ok {
		return errx.NotFound("thread not found: " + t.ThreadID)
	}
	if _, ok := s.turns[t.ID]; ok {
		return errx.Conflict("turn exists: " + t.ID)
	}
	if t.StartedAt == 0 {
		t.StartedAt = nowMs()
	}
	s.turns[t.ID] = &turnRec{Turn: t}
	return nil
}

func (s *memoryStore) UpdateTurn(ctx context.Context, id string, mut func(*Turn) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.turns[id]
	if !ok {
		return errx.NotFound("turn not found: " + id)
	}
	if err := mut(&r.Turn); err != nil {
		return err
	}
	return nil
}

func (s *memoryStore) GetTurn(ctx context.Context, id string) (Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.turns[id]
	if !ok {
		return Turn{}, errx.NotFound("turn not found: " + id)
	}
	return r.Turn, nil
}

func (s *memoryStore) ListTurns(ctx context.Context, threadID string) ([]Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Turn
	for _, r := range s.turns {
		if threadID == "" || r.Turn.ThreadID == threadID {
			out = append(out, r.Turn)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt < out[j].StartedAt })
	return out, nil
}

func (s *memoryStore) CreateElicitation(ctx context.Context, e Elicitation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.ID == "" {
		return errx.InvalidConfig("elicitation.id required")
	}
	if _, ok := s.elicits[e.ID]; ok {
		return errx.Conflict("elicitation exists: " + e.ID)
	}
	if e.CreatedAt == 0 {
		e.CreatedAt = nowMs()
	}
	if e.Status == "" {
		e.Status = "pending"
	}
	s.elicits[e.ID] = &elicitRec{E: e}
	return nil
}

func (s *memoryStore) ResolveElicitation(ctx context.Context, id string, resp any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.elicits[id]
	if !ok {
		return errx.NotFound("elicitation not found: " + id)
	}
	if r.E.Status != "pending" {
		return errx.Conflict("elicitation already resolved: " + id)
	}
	r.E.Status = "answered"
	r.E.Response = resp
	now := nowMs()
	r.E.ResolvedAt = &now
	return nil
}

func (s *memoryStore) GetElicitation(ctx context.Context, id string) (Elicitation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.elicits[id]
	if !ok {
		return Elicitation{}, errx.NotFound("elicitation not found: " + id)
	}
	return r.E, nil
}

func (s *memoryStore) ListPendingElicitations(ctx context.Context, threadID string) ([]Elicitation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Elicitation
	for _, r := range s.elicits {
		if r.E.Status == "pending" && (threadID == "" || r.E.ThreadID == threadID) {
			out = append(out, r.E)
		}
	}
	return out, nil
}

func (s *memoryStore) UpsertDevice(ctx context.Context, d Device) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d.ID == "" {
		return errx.InvalidConfig("device.id required")
	}
	if ex, ok := s.devices[d.ID]; ok {
		ex.D.Name = d.Name
		ex.D.Scopes = d.Scopes
		ex.D.LastSeen = nowMs()
		return nil
	}
	if d.CreatedAt == 0 {
		d.CreatedAt = nowMs()
	}
	d.LastSeen = nowMs()
	s.devices[d.ID] = &deviceRec{D: d}
	return nil
}

func (s *memoryStore) RevokeDevice(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.devices[id]
	if !ok {
		return errx.NotFound("device not found: " + id)
	}
	r.D.Revoked = true
	return nil
}

func (s *memoryStore) GetDevice(ctx context.Context, id string) (Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.devices[id]
	if !ok {
		return Device{}, errx.NotFound("device not found: " + id)
	}
	return r.D, nil
}

func (s *memoryStore) ListDevices(ctx context.Context) ([]Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Device
	for _, r := range s.devices {
		out = append(out, r.D)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out, nil
}

func (s *memoryStore) SetTrust(ctx context.Context, t TrustRec) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.At == 0 {
		t.At = nowMs()
	}
	s.trust[t.ProjectID] = &trustRec{T: t}
	return nil
}

func (s *memoryStore) GetTrust(ctx context.Context, projectID string) (TrustRec, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.trust[projectID]
	if !ok {
		return TrustRec{}, errx.NotFound("trust not found: " + projectID)
	}
	return r.T, nil
}

func (s *memoryStore) ListUsage(ctx context.Context, threadID string, limit int) ([]UsageRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var out []UsageRow
	for i := len(s.usages) - 1; i >= 0 && len(out) < limit; i-- {
		if threadID == "" || s.usages[i].ThreadID == threadID {
			out = append(out, s.usages[i])
		}
	}
	return out, nil
}

func (s *memoryStore) PutMemory(ctx context.Context, m MemoryEntry) (MemoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m.Scope == "global" && m.ScopeID != nil {
		return MemoryEntry{}, errx.InvalidConfig("global scope_id must be NULL")
	}
	if m.Scope != "global" && (m.ScopeID == nil || *m.ScopeID == "") {
		return MemoryEntry{}, errx.InvalidConfig("scope_id required for " + m.Scope)
	}
	if m.ID == "" {
		m.ID = string(newID())
	}
	now := nowMs()
	if m.CreatedAt == 0 {
		m.CreatedAt = now
	}
	m.UpdatedAt = now
	if m.Status == "" {
		m.Status = "active"
	}
	if m.Tags == nil {
		m.Tags = []string{}
	}
	if m.Source == nil {
		m.Source = map[string]any{}
	}
	s.memories[m.ID] = &memoryRec{M: m}
	return m, nil
}

func (s *memoryStore) ListMemories(ctx context.Context, scope, scopeID string, limit int) ([]MemoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []MemoryEntry
	for _, r := range s.memories {
		// Wildcard parity with sqlite (sqlite_extended.go): empty scope means
		// all scopes; empty scopeID means all IDs except that global still
		// requires NULL scope_id (Plan 12 §2 isolation: scope_id IS NULL).
		if scope != "" && r.M.Scope != scope {
			continue
		}
		got := ""
		if r.M.ScopeID != nil {
			got = *r.M.ScopeID
		}
		if scopeID != "" {
			if got != scopeID {
				continue
			}
		} else if scope == "global" && got != "" {
			continue
		}
		if r.M.Status == "superseded" {
			continue
		}
		out = append(out, r.M)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *memoryStore) UpdateMemory(ctx context.Context, id string, mut func(*MemoryEntry) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.memories[id]
	if !ok {
		return errx.NotFound("memory not found: " + id)
	}
	if err := mut(&r.M); err != nil {
		return err
	}
	r.M.UpdatedAt = nowMs()
	return nil
}

func (s *memoryStore) DeleteMemory(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.memories[id]; !ok {
		return errx.NotFound("memory not found: " + id)
	}
	delete(s.memories, id)
	return nil
}

func (s *memoryStore) SearchMemories(ctx context.Context, scope, scopeID, query string, limit int) ([]MemoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	q := lower(query)
	var out []MemoryEntry
	for _, r := range s.memories {
		if r.M.Status != "active" && r.M.Status != "inbox" {
			continue
		}
		if scope != "" && r.M.Scope != scope {
			continue
		}
		if scopeID != "" {
			got := ""
			if r.M.ScopeID != nil {
				got = *r.M.ScopeID
			}
			if got != scopeID {
				continue
			}
		}
		if q != "" && !contains(lower(r.M.Content), q) {
			continue
		}
		out = append(out, r.M)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *memoryStore) GetApproval(ctx context.Context, id string) (ApprovalRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.approvals[id]
	if !ok {
		return ApprovalRow{}, errx.NotFound("approval not found: " + id)
	}
	return approvalToRow(a), nil
}

func (s *memoryStore) ListApprovals(ctx context.Context, threadID, status string, limit int) ([]ApprovalRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var out []ApprovalRow
	for _, a := range s.approvals {
		if threadID != "" && a.ThreadID != threadID {
			continue
		}
		if status != "" && a.Status != status {
			continue
		}
		out = append(out, approvalToRow(a))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func approvalToRow(a *approvalRec) ApprovalRow {
	req, _ := a.Request.(map[string]any)
	resp, _ := a.Response.(map[string]any)
	return ApprovalRow{
		ID: a.ID, ThreadID: a.ThreadID, Tool: a.Tool, Kind: a.Kind,
		Status: a.Status, Request: req, Response: resp,
		CreatedAt: a.CreatedAt, ResolvedAt: a.ResolvedAt, Winner: a.Winner,
	}
}

func (s *memoryStore) BlobGC(ctx context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := nowMs() - 7*24*60*60*1000
	n := 0
	for k, b := range s.blobs {
		if b.Ref <= 0 && b.Updated < cutoff {
			delete(s.blobs, k)
			n++
		}
	}
	return n, nil
}
