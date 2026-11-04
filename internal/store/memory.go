//go:build nosqlite

package store

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"nekomata/internal/domain"
	"nekomata/internal/errx"
)

// memoryStore is the M0 stdlib-only backend (same Store interface as SQLite).
// Persistence: optional JSONL snapshot file (dir-based), fsync on checkpoint.
type memoryStore struct {
	mu        sync.Mutex
	projects  map[string]projectRec
	threads   map[string]*threadRec
	items     map[string][]Item // threadID -> items sorted by seq
	approvals map[string]*approvalRec
	blobs     map[string]*blobRec
	usages    []UsageRow
	turns     map[string]*turnRec
	elicits   map[string]*elicitRec
	devices   map[string]*deviceRec
	memories  map[string]*memoryRec
	trust     map[string]*trustRec
	snapDir   string
}

type turnRec struct {
	Turn Turn
}

type elicitRec struct {
	E Elicitation
}

type deviceRec struct {
	D Device
}

type memoryRec struct {
	M MemoryEntry
}

type trustRec struct {
	T TrustRec
}

type projectRec struct {
	ID, Name, RootPath string
	CreatedAt          int64
}

type threadRec struct {
	Thread Thread
}

type approvalRec struct {
	ID, ThreadID, Tool, Kind string
	Request                  any
	Status                   string
	Response                 any
	CreatedAt, ResolvedAt    int64
	Winner                   string
}

type blobRec struct {
	SHA256  string
	Size    int64
	MIME    string
	Ref     int
	Updated int64
}

func Open(path string) (Store, error) {
	return OpenMemory()
}

func OpenMemory() (Store, error) {
	return &memoryStore{
		projects:  map[string]projectRec{},
		threads:   map[string]*threadRec{},
		items:     map[string][]Item{},
		approvals: map[string]*approvalRec{},
		blobs:     map[string]*blobRec{},
		turns:     map[string]*turnRec{},
		elicits:   map[string]*elicitRec{},
		devices:   map[string]*deviceRec{},
		memories:  map[string]*memoryRec{},
		trust:     map[string]*trustRec{},
	}, nil
}

func OpenWithDir(dir string) (Store, error) {
	st, err := OpenMemory()
	if err != nil {
		return nil, err
	}
	if ms, ok := st.(*memoryStore); ok {
		ms.snapDir = dir
		_ = ms.Restore()
	}
	return st, nil
}

func (s *memoryStore) Close() error { return nil }

func (s *memoryStore) Checkpoint(ctx context.Context) error { return nil }

func nowMs() int64 { return time.Now().UTC().UnixMilli() }

func (s *memoryStore) CreateProject(ctx context.Context, id, name, rootPath string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.projects[id]; ok {
		return errx.Conflict("project exists: " + id)
	}
	s.projects[id] = projectRec{ID: id, Name: name, RootPath: rootPath, CreatedAt: nowMs()}
	return nil
}

func (s *memoryStore) CreateThread(ctx context.Context, t Thread) error {
	if err := domain.ValidateThread(Thread(t)); err != nil {
		return errx.Wrap(errx.KindInvalidConfig, "invalid thread", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.threads[t.ID]; ok {
		return errx.Conflict("thread exists: " + t.ID)
	}
	cp := t
	cp.LastSeq = 0
	s.threads[t.ID] = &threadRec{Thread: cp}
	s.items[t.ID] = []Item{}
	return nil
}

func (s *memoryStore) GetThread(ctx context.Context, id string) (Thread, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.threads[id]
	if !ok {
		return Thread{}, errx.NotFound("thread not found: " + id)
	}
	return r.Thread, nil
}

func (s *memoryStore) ListThreads(ctx context.Context, projectID string, limit int, cursor string) ([]Thread, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var out []Thread
	for _, r := range s.threads {
		if projectID == "" || r.Thread.ProjectID == projectID {
			out = append(out, r.Thread)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	next := ""
	if len(out) > limit {
		next = out[limit].ID
		out = out[:limit]
	}
	return out, next, nil
}

func (s *memoryStore) UpdateThread(ctx context.Context, id string, mut func(*Thread) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.threads[id]
	if !ok {
		return errx.NotFound("thread not found: " + id)
	}
	if err := mut(&r.Thread); err != nil {
		return err
	}
	if err := domain.ValidateThread(Thread(r.Thread)); err != nil {
		return errx.Wrap(errx.KindInvalidConfig, "invalid thread", err)
	}
	r.Thread.UpdatedAt = nowMs()
	return nil
}

func (s *memoryStore) AppendItem(ctx context.Context, it Item) (Item, error) {
	items, err := s.AppendItems(ctx, []Item{it})
	if err != nil {
		return Item{}, err
	}
	return items[0], nil
}

func (s *memoryStore) AppendItems(ctx context.Context, items []Item) ([]Item, error) {
	if len(items) == 0 {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Item, 0, len(items))
	for _, it := range items {
		cp := Item(it)
		cp.Seq = 1 // for validation only
		if err := domain.ValidateItem(domain.Item(cp)); err != nil {
			return nil, errx.Wrap(errx.KindInvalidConfig, "invalid item", err)
		}
		if it.ThreadID == "" {
			return nil, errx.InvalidConfig("item.thread_id required")
		}
		r, ok := s.threads[it.ThreadID]
		if !ok {
			return nil, errx.NotFound("thread not found: " + it.ThreadID)
		}
		seq := r.Thread.LastSeq + 1
		it.Seq = seq
		if it.ID == "" {
			it.ID = string(domain.NewID())
		}
		if it.CreatedAt == 0 {
			it.CreatedAt = nowMs()
		}
		r.Thread.LastSeq = seq
		r.Thread.UpdatedAt = nowMs()
		s.items[it.ThreadID] = append(s.items[it.ThreadID], it)
		out = append(out, it)
	}
	return out, nil
}

func (s *memoryStore) MarkSuperseded(ctx context.Context, threadID string, from, to int64, compactionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.threads[threadID]; !ok {
		return errx.NotFound("thread not found: " + threadID)
	}
	for i, it := range s.items[threadID] {
		if it.Seq >= from && it.Seq <= to && it.SupersededBy == nil && it.ID != compactionID {
			if pinned, _ := it.Payload["pinned"].(bool); pinned {
				continue
			}
			id := compactionID
			s.items[threadID][i].SupersededBy = &id
		}
	}
	return nil
}

func (s *memoryStore) RevertCompaction(ctx context.Context, compactionID string) ([]ItemSeed, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var threadID string
	found := false
	for tid, list := range s.items {
		for _, it := range list {
			if it.ID == compactionID {
				threadID = tid
				found = true
			}
		}
	}
	if !found {
		return nil, errx.NotFound("compaction not found: " + compactionID)
	}
	for tid, list := range s.items {
		for i := range list {
			if list[i].SupersededBy != nil && *list[i].SupersededBy == compactionID {
				s.items[tid][i].SupersededBy = nil
			}
		}
	}
	for tid, list := range s.items {
		for i := range list {
			if list[i].ID == compactionID {
				m := list[i].Payload
				if m == nil {
					m = map[string]any{}
				}
				m["reverted"] = true
				s.items[tid][i].Payload = m
			}
		}
	}
	return []ItemSeed{{ThreadID: threadID, Kind: domain.KindNotice, Origin: domain.OriginSystem, Payload: map[string]any{"level": "info", "text": "compaction reverted: " + compactionID}}}, nil
}

func (s *memoryStore) ListItems(ctx context.Context, threadID string, afterSeq int64, limit int) ([]Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > 2000 {
		limit = 200
	}
	var out []Item
	for _, it := range s.items[threadID] {
		if it.Seq > afterSeq {
			out = append(out, it)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *memoryStore) SearchItems(ctx context.Context, query string, projectID *string, limit int) ([]Hit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	q := strings.ToLower(query)
	var out []Hit
	for tid, list := range s.items {
		if projectID != nil {
			th, ok := s.threads[tid]
			if !ok || th.Thread.ProjectID != *projectID {
				continue
			}
		}
		for _, it := range list {
			if it.Status == "in_progress" {
				continue
			}
			if it.Vis&int(domain.VisMemory) == 0 {
				continue
			}
			txt := indexText(domain.Item(it))
			if txt == "" {
				continue
			}
			if strings.Contains(strings.ToLower(txt), q) {
				out = append(out, Hit{ThreadID: tid, Seq: it.Seq, Kind: it.Kind, Text: txt})
				if len(out) >= limit {
					return out, nil
				}
			}
		}
	}
	return out, nil
}

func indexText(it domain.Item) string {
	switch it.Kind {
	case domain.KindUserMessage, domain.KindSteering, domain.KindAssistantMessage, domain.KindMemoryInjection:
		if v, ok := it.Payload["text"].(string); ok {
			return v
		}
	case domain.KindToolResult:
		if v, ok := it.Payload["text"].(string); ok {
			return v
		}
	case domain.KindCompaction:
		if v, ok := it.Payload["summary"].(string); ok {
			return v
		}
	}
	return ""
}

func (s *memoryStore) CreateApproval(ctx context.Context, id, threadID string, tool, kind string, req any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.approvals[id]; ok {
		return errx.Conflict("approval exists: " + id)
	}
	s.approvals[id] = &approvalRec{ID: id, ThreadID: threadID, Tool: tool, Kind: kind, Request: req, Status: "pending", CreatedAt: nowMs()}
	return nil
}

func (s *memoryStore) CASApproval(ctx context.Context, id, fromStatus, toStatus string, resp any) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.approvals[id]
	if !ok {
		return false, errx.NotFound("approval not found: " + id)
	}
	if a.Status != fromStatus {
		return false, nil
	}
	a.Status = toStatus
	a.Response = resp
	a.ResolvedAt = nowMs()
	return true, nil
}

func (s *memoryStore) AddUsage(ctx context.Context, row UsageRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if row.ID == "" {
		row.ID = string(domain.NewID())
	}
	if row.CreatedAt == 0 {
		row.CreatedAt = nowMs()
	}
	s.usages = append(s.usages, row)
	return nil
}

func (s *memoryStore) UpsertBlob(ctx context.Context, sha256 string, size int64, mime string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b, ok := s.blobs[sha256]; ok {
		b.Size = size
		b.MIME = mime
		b.Updated = nowMs()
		return nil
	}
	s.blobs[sha256] = &blobRec{SHA256: sha256, Size: size, MIME: mime, Updated: nowMs()}
	return nil
}

func (s *memoryStore) BlobRef(ctx context.Context, sha256 string, delta int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.blobs[sha256]
	if !ok {
		b = &blobRec{SHA256: sha256, Updated: nowMs()}
		s.blobs[sha256] = b
	}
	b.Ref += delta
	b.Updated = nowMs()
	return nil
}

func (s *memoryStore) RecoverInterrupted(ctx context.Context) ([]ItemSeed, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var seeds []ItemSeed
	for tid, list := range s.items {
		for i := range list {
			if list[i].Status == "in_progress" {
				s.items[tid][i].Status = "interrupted"
				if list[i].Kind == domain.KindToolCall {
					callID, _ := list[i].Payload["call_id"].(string)
					name, _ := list[i].Payload["name"].(string)
					seeds = append(seeds, ItemSeed{
						ThreadID: tid, Kind: domain.KindToolResult, Origin: domain.OriginTool,
						Payload: map[string]any{"call_id": callID, "name": name, "ok": false, "text": "", "error": "interrupted"},
					})
				}
			}
		}
	}
	return seeds, nil
}

var _ = fmt.Sprint
