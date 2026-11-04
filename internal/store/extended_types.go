package store

import "nekomata/internal/domain"

type Turn = domain.Turn

type Elicitation struct {
	ID         string
	ThreadID   string
	Schema     map[string]any
	Prompt     string
	Status     string
	Response   any
	CreatedAt  int64
	ResolvedAt *int64
}

type Device struct {
	ID        string
	Name      string
	Pubkey    []byte
	Scopes    []string
	CreatedAt int64
	LastSeen  int64
	Revoked   bool
}

type MemoryEntry struct {
	ID         string
	Scope      string
	ScopeID    *string
	Kind       string
	Content    string
	Tags       []string
	Source     map[string]any
	Status     string
	Supersedes *string
	Pinned     bool
	CreatedAt  int64
	UpdatedAt  int64
	LastUsedAt *int64
	UseCount   int
	Embedding  []byte
}

type TrustRec struct {
	ProjectID   string
	Fingerprint string
	DecidedBy   string
	At          int64
}
