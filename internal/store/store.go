package store

import (
	"context"

	"nekomata/internal/domain"
)

// Type aliases keep the Store boundary identical across backends.
// M0 default is memory.go (!sqlite); WAL/SQLite lives in sqlite.go (tag sqlite).
type Thread = domain.Thread
type Item = domain.Item
type Origin = domain.Origin

// Store is the persistence boundary (see Plan 03 S4).
type Store interface {
	CreateProject(ctx context.Context, id, name, rootPath string) error
	CreateThread(ctx context.Context, t Thread) error
	GetThread(ctx context.Context, id string) (Thread, error)
	ListThreads(ctx context.Context, projectID string, limit int, cursor string) ([]Thread, string, error)
	UpdateThread(ctx context.Context, id string, mut func(*Thread) error) error
	AppendItem(ctx context.Context, it Item) (Item, error)
	AppendItems(ctx context.Context, items []Item) ([]Item, error)
	MarkSuperseded(ctx context.Context, threadID string, from, to int64, compactionID string) error
	RevertCompaction(ctx context.Context, compactionID string) ([]ItemSeed, error)
	ListItems(ctx context.Context, threadID string, afterSeq int64, limit int) ([]Item, error)
	SearchItems(ctx context.Context, query string, limit int) ([]Hit, error)
	CASApproval(ctx context.Context, id, fromStatus, toStatus string, resp any) (bool, error)
	CreateApproval(ctx context.Context, id, threadID string, tool, kind string, req any) error
	AddUsage(ctx context.Context, row UsageRow) error
	BlobRef(ctx context.Context, sha256 string, delta int) error
	UpsertBlob(ctx context.Context, sha256 string, size int64, mime string) error
	RecoverInterrupted(ctx context.Context) ([]ItemSeed, error)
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
