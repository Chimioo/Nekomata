package store

import (
	"context"

	"nekomata/internal/domain"
)

// Type aliases keep the Store boundary identical across backends.
// Canonical backend is SQLite (Plan 03); the in-memory backend stays available
// for offline builds via -tags nosqlite and for focused tests.
type Thread = domain.Thread
type Item = domain.Item
type Origin = domain.Origin

// Store is the persistence boundary (see Plan 03 S4).
// seq is never allocated by callers: AppendItem/AppendItems assign it inside
// the commit transaction (threads.last_seq+1).
type Store interface {
	// project/thread
	CreateProject(ctx context.Context, id, name, rootPath string) error
	CreateThread(ctx context.Context, t Thread) error
	GetThread(ctx context.Context, id string) (Thread, error)
	ListThreads(ctx context.Context, projectID string, limit int, cursor string) ([]Thread, string, error)
	UpdateThread(ctx context.Context, id string, mut func(*Thread) error) error

	// items
	AppendItem(ctx context.Context, it Item) (Item, error)
	AppendItems(ctx context.Context, items []Item) ([]Item, error)
	MarkSuperseded(ctx context.Context, threadID string, from, to int64, compactionID string) error
	RevertCompaction(ctx context.Context, compactionID string) ([]ItemSeed, error)
	ListItems(ctx context.Context, threadID string, afterSeq int64, limit int) ([]Item, error)
	// SearchItems searches FTS. projectID nil means all projects (admin paths);
	// memory injection must pass a concrete project (Plan 12 S4).
	SearchItems(ctx context.Context, query string, projectID *string, limit int) ([]Hit, error)

	// turns
	CreateTurn(ctx context.Context, t Turn) error
	UpdateTurn(ctx context.Context, id string, mut func(*Turn) error) error
	GetTurn(ctx context.Context, id string) (Turn, error)
	ListTurns(ctx context.Context, threadID string) ([]Turn, error)

	// approvals (race authoritative state lives in gateway; these mirror for replay)
	CreateApproval(ctx context.Context, id, threadID string, tool, kind string, req any) error
	CASApproval(ctx context.Context, id, fromStatus, toStatus string, resp any) (bool, error)
	GetApproval(ctx context.Context, id string) (ApprovalRow, error)
	ListApprovals(ctx context.Context, threadID, status string, limit int) ([]ApprovalRow, error)

	// elicitations (persisted separately from approvals, Plan 01 S5/03)
	CreateElicitation(ctx context.Context, e Elicitation) error
	ResolveElicitation(ctx context.Context, id string, resp any) error
	GetElicitation(ctx context.Context, id string) (Elicitation, error)
	ListPendingElicitations(ctx context.Context, threadID string) ([]Elicitation, error)

	// usage
	AddUsage(ctx context.Context, row UsageRow) error
	ListUsage(ctx context.Context, threadID string, limit int) ([]UsageRow, error)

	// devices
	UpsertDevice(ctx context.Context, d Device) error
	RevokeDevice(ctx context.Context, id string) error
	GetDevice(ctx context.Context, id string) (Device, error)
	ListDevices(ctx context.Context) ([]Device, error)

	// trust (workspace trust fingerprint)
	SetTrust(ctx context.Context, t TrustRec) error
	GetTrust(ctx context.Context, projectID string) (TrustRec, error)

	// memories
	PutMemory(ctx context.Context, m MemoryEntry) (MemoryEntry, error)
	ListMemories(ctx context.Context, scope, scopeID string, limit int) ([]MemoryEntry, error)
	UpdateMemory(ctx context.Context, id string, mut func(*MemoryEntry) error) error
	DeleteMemory(ctx context.Context, id string) error
	SearchMemories(ctx context.Context, scope, scopeID, query string, limit int) ([]MemoryEntry, error)

	// blobs
	UpsertBlob(ctx context.Context, sha256 string, size int64, mime string) error
	BlobRef(ctx context.Context, sha256 string, delta int) error
	BlobGC(ctx context.Context) (int, error)

	// lifecycle
	RecoverInterrupted(ctx context.Context) ([]ItemSeed, error)
	Snapshot(ctx context.Context) error
	Checkpoint(ctx context.Context) error
	Close() error
}

type ItemSeed struct {
	ThreadID string
	Kind     string
	Origin   Origin
	Payload  map[string]any
	Text     string
}

type Hit struct {
	ThreadID string
	Seq      int64
	Kind     string
	Text     string
}

type ApprovalRow struct {
	ID         string
	ThreadID   string
	Tool       string
	Kind       string
	Status     string
	Request    map[string]any
	Response   map[string]any
	CreatedAt  int64
	ResolvedAt int64
	Winner     string
}

type UsageRow struct {
	ID           string
	ThreadID     string
	TurnID       *string
	Provider     string
	Model        string
	InTok        int64
	OutTok       int64
	CacheRead    int64
	CacheWrite   int64
	ReasoningTok int64
	CostMicro    int64
	LatencyMs    int64
	CreatedAt    int64
}
