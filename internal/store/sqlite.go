//go:build !nosqlite

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
	"nekomata/internal/domain"
	"nekomata/internal/errx"
)

const schemaV3 = `
PRAGMA journal_mode=WAL;
CREATE TABLE IF NOT EXISTS projects(
  id TEXT PRIMARY KEY, name TEXT NOT NULL, root_path TEXT NOT NULL,
  executor_id TEXT NOT NULL DEFAULT 'local',
  memory_mode TEXT NOT NULL DEFAULT 'inherit',
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS threads(
  id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id),
  title TEXT NOT NULL DEFAULT 'untitled',
  parent_thread_id TEXT, fork_at_seq INTEGER,
  profile JSON NOT NULL DEFAULT '{}', overrides JSON NOT NULL DEFAULT '{}',
  memory_mode TEXT NOT NULL DEFAULT 'inherit' CHECK(memory_mode IN ('inherit','on','off')),
  last_seq INTEGER NOT NULL DEFAULT 0,
  archived INTEGER NOT NULL DEFAULT 0 CHECK(archived IN (0,1,2)),
  created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS turns(
  id TEXT PRIMARY KEY, thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
  seq_start INTEGER, seq_end INTEGER, status TEXT NOT NULL CHECK(status IN ('running','completed','failed','cancelled','interrupted')),
  step INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, ended_at INTEGER
);
CREATE INDEX IF NOT EXISTS idx_turns_thread ON turns(thread_id);
CREATE TABLE IF NOT EXISTS items(
  id TEXT PRIMARY KEY, thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
  seq INTEGER NOT NULL CHECK(seq>0), turn_id TEXT REFERENCES turns(id),
  kind TEXT NOT NULL, origin TEXT NOT NULL, model_role TEXT,
  vis INTEGER NOT NULL, status TEXT NOT NULL CHECK(status IN ('in_progress','completed','failed','cancelled','interrupted')),
  superseded_by TEXT REFERENCES items(id),
  anchor_seq INTEGER, anchor_after INTEGER NOT NULL DEFAULT 0 CHECK(anchor_after IN (0,1)),
  payload JSON NOT NULL, provider_data JSON,
  created_at INTEGER NOT NULL,
  UNIQUE(thread_id, seq)
);
CREATE INDEX IF NOT EXISTS idx_items_status ON items(status);
CREATE INDEX IF NOT EXISTS idx_items_turn ON items(turn_id);
CREATE INDEX IF NOT EXISTS idx_items_superseded ON items(superseded_by);
CREATE INDEX IF NOT EXISTS idx_items_callid ON items(json_extract(payload,'$.call_id'));
CREATE TABLE IF NOT EXISTS approvals(
  id TEXT PRIMARY KEY, thread_id TEXT REFERENCES threads(id) ON DELETE CASCADE, item_id TEXT REFERENCES items(id),
  tool TEXT NOT NULL, kind TEXT NOT NULL DEFAULT 'tool' CHECK(kind IN ('tool','pair','trust')),
  request JSON NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','approved','denied','expired')),
  response JSON, created_at INTEGER NOT NULL, resolved_at INTEGER,
  winner_device TEXT
);
CREATE INDEX IF NOT EXISTS idx_approvals_thread_status ON approvals(thread_id, status);
CREATE TABLE IF NOT EXISTS elicitations(
  id TEXT PRIMARY KEY, thread_id TEXT REFERENCES threads(id) ON DELETE CASCADE,
  schema_json JSON NOT NULL, prompt TEXT, status TEXT NOT NULL DEFAULT 'pending',
  response JSON, created_at INTEGER NOT NULL, resolved_at INTEGER
);
CREATE TABLE IF NOT EXISTS usage(
  id TEXT PRIMARY KEY, thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE, turn_id TEXT REFERENCES turns(id) ON DELETE SET NULL,
  provider TEXT NOT NULL, model TEXT NOT NULL,
  in_tok INTEGER NOT NULL DEFAULT 0, out_tok INTEGER NOT NULL DEFAULT 0,
  cache_read INTEGER NOT NULL DEFAULT 0, cache_write INTEGER NOT NULL DEFAULT 0,
  reasoning_tok INTEGER NOT NULL DEFAULT 0,
  cost_micro INTEGER NOT NULL DEFAULT 0, latency_ms INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_usage_thread ON usage(thread_id, created_at);
CREATE TABLE IF NOT EXISTS devices(
  id TEXT PRIMARY KEY, name TEXT NOT NULL, pubkey BLOB NOT NULL UNIQUE,
  scopes JSON NOT NULL, created_at INTEGER NOT NULL,
  last_seen INTEGER NOT NULL, revoked INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS blobs(
  sha256 TEXT PRIMARY KEY, size INTEGER NOT NULL, mime TEXT,
  refcount INTEGER NOT NULL DEFAULT 0 CHECK(refcount>=0), created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS memories(
  id TEXT PRIMARY KEY, scope TEXT NOT NULL CHECK(scope IN ('global','project','session')), scope_id TEXT CHECK((scope='global' AND scope_id IS NULL) OR (scope!='global' AND scope_id IS NOT NULL)),
  kind TEXT NOT NULL, content TEXT NOT NULL, tags JSON NOT NULL DEFAULT '[]',
  source JSON NOT NULL DEFAULT '{}', status TEXT NOT NULL DEFAULT 'active',
  supersedes TEXT, pinned INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  last_used_at INTEGER, use_count INTEGER NOT NULL DEFAULT 0,
  embedding BLOB
);
CREATE VIRTUAL TABLE IF NOT EXISTS items_fts USING fts5(thread_id, seq UNINDEXED, kind UNINDEXED, text, tokenize='trigram');
CREATE VIRTUAL TABLE IF NOT EXISTS memories_fts USING fts5(id UNINDEXED, scope UNINDEXED, scope_id UNINDEXED, content, tokenize='trigram');
CREATE TABLE IF NOT EXISTS trust(
  project_id TEXT NOT NULL PRIMARY KEY,
  fingerprint TEXT NOT NULL,
  decided_by TEXT NOT NULL,
  decided_at INTEGER NOT NULL
);
CREATE TRIGGER IF NOT EXISTS items_fts_delete AFTER DELETE ON items BEGIN
  DELETE FROM items_fts WHERE thread_id=old.thread_id AND seq=old.seq;
END;
`

type sqliteStore struct {
	db   *sql.DB
	path string
	mu   sync.Mutex
}

func Open(path string) (Store, error) {
	dsn := fmt.Sprintf("file:%s?cache=shared&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	s := &sqliteStore{db: db, path: path}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func OpenMemory() (Store, error) {
	db, err := sql.Open("sqlite", ":memory:?cache=shared&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &sqliteStore{db: db, path: ":memory:"}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *sqliteStore) migrate() error {
	var v int
	_ = s.db.QueryRow("PRAGMA user_version").Scan(&v)
	if v >= 3 {
		return nil
	}
	// Fresh databases and pre-v3 databases converge on schemaV3; every DDL
	// statement is idempotent (CREATE ... IF NOT EXISTS).
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("migrate begin: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(schemaV3); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	if _, err := tx.Exec("PRAGMA user_version = 3"); err != nil {
		return fmt.Errorf("migrate version: %w", err)
	}
	return tx.Commit()
}

func (s *sqliteStore) Close() error { return s.db.Close() }

func (s *sqliteStore) Checkpoint(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	return err
}

func canon(v any) string {
	if v == nil {
		return "{}"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func nowMs() int64 { return time.Now().UTC().UnixMilli() }

func (s *sqliteStore) CreateProject(ctx context.Context, id, name, rootPath string) error {
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO projects(id,name,root_path,created_at) VALUES(?,?,?,?)",
		id, name, rootPath, nowMs())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "PRIMARY") {
			return errx.Conflict("project exists: " + id)
		}
		return errx.Wrap(errx.KindInternal, "create project", err)
	}
	return nil
}

func (s *sqliteStore) CreateThread(ctx context.Context, t domain.Thread) error {
	if err := domain.ValidateThread(t); err != nil {
		return errx.Wrap(errx.KindInvalidConfig, "invalid thread", err)
	}
	prof := canon(t.Profile)
	ov := canon(t.Overrides)
	if t.Overrides == nil {
		ov = "{}"
	}
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO threads(id,project_id,title,parent_thread_id,fork_at_seq,profile,overrides,memory_mode,last_seq,archived,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
		t.ID, t.ProjectID, t.Title, t.ParentThreadID, t.ForkAtSeq, prof, ov, orDefault(t.MemoryMode, "inherit"), 0, t.Archived, t.CreatedAt, t.UpdatedAt)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "PRIMARY") {
			return errx.Conflict("thread exists: " + t.ID)
		}
		return errx.Wrap(errx.KindInternal, "create thread", err)
	}
	return nil
}

func orDefault(v, d string) string {
	if v == "" {
		return d
	}
	return v
}

func scanThread(row *sql.Row) (domain.Thread, error) {
	var t domain.Thread
	var parent sql.NullString
	var fork sql.NullInt64
	var prof, ov string
	var memMode string
	err := row.Scan(&t.ID, &t.ProjectID, &t.Title, &parent, &fork, &prof, &ov, &memMode, &t.LastSeq, &t.Archived, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return t, err
	}
	if parent.Valid {
		t.ParentThreadID = &parent.String
	}
	if fork.Valid {
		v := fork.Int64
		t.ForkAtSeq = &v
	}
	t.MemoryMode = memMode
	_ = json.Unmarshal([]byte(prof), &t.Profile)
	_ = json.Unmarshal([]byte(ov), &t.Overrides)
	var pm map[string]any
	if err := json.Unmarshal([]byte(prof), &pm); err == nil {
		if v, ok := pm["provider_id"].(string); ok {
			t.Profile.ProviderID = v
		}
		if v, ok := pm["model"].(string); ok {
			t.Profile.Model = v
		}
		if v, ok := pm["reasoning_effort"].(string); ok {
			t.Profile.ReasoningEffort = v
		}
		if v, ok := pm["perm_mode"].(string); ok {
			t.Profile.PermMode = v
		}
		if v, ok := pm["sandbox_mode"].(string); ok {
			t.Profile.SandboxMode = v
		}
	}
	return t, nil
}

func (s *sqliteStore) GetThread(ctx context.Context, id string) (domain.Thread, error) {
	row := s.db.QueryRowContext(ctx,
		"SELECT id,project_id,title,parent_thread_id,fork_at_seq,profile,overrides,memory_mode,last_seq,archived,created_at,updated_at FROM threads WHERE id=?", id)
	t, err := scanThread(row)
	if err == sql.ErrNoRows {
		return t, errx.NotFound("thread not found: " + id)
	}
	if err != nil {
		return t, errx.Wrap(errx.KindInternal, "get thread", err)
	}
	return t, nil
}

func (s *sqliteStore) ListThreads(ctx context.Context, projectID string, limit int, cursor string) ([]domain.Thread, string, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	// Empty projectID lists every project (Plan 01: projectId optional).
	// This matches the memory backend wildcard so `thread/list{}` works.
	var rows *sql.Rows
	var err error
	if projectID == "" {
		rows, err = s.db.QueryContext(ctx,
			"SELECT id,project_id,title,parent_thread_id,fork_at_seq,profile,overrides,memory_mode,last_seq,archived,created_at,updated_at FROM threads ORDER BY updated_at DESC LIMIT ?",
			limit+1)
	} else {
		rows, err = s.db.QueryContext(ctx,
			"SELECT id,project_id,title,parent_thread_id,fork_at_seq,profile,overrides,memory_mode,last_seq,archived,created_at,updated_at FROM threads WHERE project_id=? ORDER BY updated_at DESC LIMIT ?",
			projectID, limit+1)
	}
	if err != nil {
		return nil, "", errx.Wrap(errx.KindInternal, "list threads", err)
	}
	defer rows.Close()
	var out []domain.Thread
	for rows.Next() {
		var t domain.Thread
		var parent sql.NullString
		var fork sql.NullInt64
		var prof, ov string
		if err := rows.Scan(&t.ID, &t.ProjectID, &t.Title, &parent, &fork, &prof, &ov, &t.MemoryMode, &t.LastSeq, &t.Archived, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, "", errx.Wrap(errx.KindInternal, "scan thread", err)
		}
		if parent.Valid {
			t.ParentThreadID = &parent.String
		}
		if fork.Valid {
			v := fork.Int64
			t.ForkAtSeq = &v
		}
		_ = json.Unmarshal([]byte(prof), &t.Profile)
		_ = json.Unmarshal([]byte(ov), &t.Overrides)
		out = append(out, t)
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = out[len(out)-1].ID
	}
	return out, next, nil
}

func (s *sqliteStore) UpdateThread(ctx context.Context, id string, mut func(*domain.Thread) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errx.Wrap(errx.KindInternal, "begin", err)
	}
	defer tx.Rollback()
	row := tx.QueryRowContext(ctx,
		"SELECT id,project_id,title,parent_thread_id,fork_at_seq,profile,overrides,memory_mode,last_seq,archived,created_at,updated_at FROM threads WHERE id=?", id)
	t, err := scanThread(row)
	if err == sql.ErrNoRows {
		return errx.NotFound("thread not found: " + id)
	}
	if err != nil {
		return errx.Wrap(errx.KindInternal, "get thread", err)
	}
	if err := mut(&t); err != nil {
		return err
	}
	if err := domain.ValidateThread(t); err != nil {
		return errx.Wrap(errx.KindInvalidConfig, "invalid thread", err)
	}
	prof := canon(t.Profile)
	ov := canon(t.Overrides)
	t.UpdatedAt = nowMs()
	_, err = tx.ExecContext(ctx,
		"UPDATE threads SET project_id=?,title=?,parent_thread_id=?,fork_at_seq=?,profile=?,overrides=?,memory_mode=?,archived=?,updated_at=? WHERE id=?",
		t.ProjectID, t.Title, t.ParentThreadID, t.ForkAtSeq, prof, ov, orDefault(t.MemoryMode, "inherit"), t.Archived, t.UpdatedAt, t.ID)
	if err != nil {
		return errx.Wrap(errx.KindInternal, "update thread", err)
	}
	return tx.Commit()
}

func scanItem(rows interface {
	Scan(dest ...any) error
}) (domain.Item, error) {
	var it domain.Item
	var turnID sql.NullString
	var modelRole sql.NullString
	var superseded sql.NullString
	var anchorSeq sql.NullInt64
	var anchorAfter int
	var payload, providerData sql.NullString
	err := rows.Scan(&it.ID, &it.ThreadID, &it.Seq, &turnID, &it.Kind, &it.Origin, &modelRole, &it.Vis, &it.Status, &superseded, &anchorSeq, &anchorAfter, &payload, &providerData, &it.CreatedAt)
	if err != nil {
		return it, err
	}
	if turnID.Valid {
		it.TurnID = &turnID.String
	}
	if modelRole.Valid {
		it.ModelRole = domain.ModelRole(modelRole.String)
	}
	if superseded.Valid {
		it.SupersededBy = &superseded.String
	}
	if anchorSeq.Valid {
		v := anchorSeq.Int64
		it.AnchorSeq = &v
	}
	it.AnchorAfter = anchorAfter == 1
	if payload.Valid && payload.String != "" {
		_ = json.Unmarshal([]byte(payload.String), &it.Payload)
	}
	if it.Payload == nil {
		it.Payload = map[string]any{}
	}
	if providerData.Valid && providerData.String != "" {
		_ = json.Unmarshal([]byte(providerData.String), &it.ProviderData)
	}
	return it, nil
}

// AppendItem allocates seq inside the commit transaction (last_seq+1).
func (s *sqliteStore) AppendItem(ctx context.Context, it domain.Item) (domain.Item, error) {
	items, err := s.AppendItems(ctx, []domain.Item{it})
	if err != nil {
		return domain.Item{}, err
	}
	return items[0], nil
}

func (s *sqliteStore) AppendItems(ctx context.Context, items []domain.Item) ([]domain.Item, error) {
	if len(items) == 0 {
		return nil, nil
	}
	for _, it := range items {
		// Validate without seq (seq assigned here).
		cp := it
		cp.Seq = 1
		if err := domain.ValidateItem(cp); err != nil {
			return nil, errx.Wrap(errx.KindInvalidConfig, "invalid item", err)
		}
		if it.ThreadID == "" {
			return nil, errx.InvalidConfig("item.thread_id required")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, errx.Wrap(errx.KindInternal, "begin", err)
	}
	defer tx.Rollback()
	out := make([]domain.Item, 0, len(items))
	for _, it := range items {
		var lastSeq int64
		err := tx.QueryRowContext(ctx, "SELECT last_seq FROM threads WHERE id=?", it.ThreadID).Scan(&lastSeq)
		if err == sql.ErrNoRows {
			return nil, errx.NotFound("thread not found: " + it.ThreadID)
		}
		if err != nil {
			return nil, errx.Wrap(errx.KindInternal, "read last_seq", err)
		}
		seq := lastSeq + 1
		it.Seq = seq
		if it.ID == "" {
			it.ID = string(domain.NewID())
		}
		if it.CreatedAt == 0 {
			it.CreatedAt = nowMs()
		}
		payload := canon(it.Payload)
		var prov any
		if it.ProviderData != nil {
			prov = canon(it.ProviderData)
		}
		var turnID any
		if it.TurnID != nil {
			turnID = *it.TurnID
		}
		var modelRole any
		if it.ModelRole != "" {
			modelRole = string(it.ModelRole)
		}
		var superseded any
		if it.SupersededBy != nil {
			superseded = *it.SupersededBy
		}
		var anchorSeq any
		if it.AnchorSeq != nil {
			anchorSeq = *it.AnchorSeq
		}
		anchorAfter := 0
		if it.AnchorAfter {
			anchorAfter = 1
		}
		_, err = tx.ExecContext(ctx,
			"INSERT INTO items(id,thread_id,seq,turn_id,kind,origin,model_role,vis,status,superseded_by,anchor_seq,anchor_after,payload,provider_data,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			it.ID, it.ThreadID, it.Seq, turnID, it.Kind, string(it.Origin), modelRole, it.Vis, it.Status, superseded, anchorSeq, anchorAfter, payload, prov, it.CreatedAt)
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return nil, errx.Conflict(fmt.Sprintf("seq conflict thread=%s seq=%d", it.ThreadID, seq))
			}
			return nil, errx.Wrap(errx.KindInternal, "insert item", err)
		}
		_, err = tx.ExecContext(ctx, "UPDATE threads SET last_seq=?, updated_at=? WHERE id=?", seq, nowMs(), it.ThreadID)
		if err != nil {
			return nil, errx.Wrap(errx.KindInternal, "bump last_seq", err)
		}
		// FTS index (only completed/memory-visible kinds)
		if it.Status == "completed" && it.Vis&int(domain.VisMemory) != 0 {
			if txt := extractIndexText(it); txt != "" {
				_, _ = tx.ExecContext(ctx, "INSERT INTO items_fts(thread_id,seq,kind,text) VALUES(?,?,?,?)", it.ThreadID, seq, it.Kind, txt)
			}
		}
		out = append(out, it)
	}
	if err := tx.Commit(); err != nil {
		return nil, errx.Wrap(errx.KindInternal, "commit", err)
	}
	return out, nil
}

func extractIndexText(it domain.Item) string {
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

func (s *sqliteStore) MarkSuperseded(ctx context.Context, threadID string, from, to int64, compactionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Pinned items (payload.pinned=true) are never covered (Plan 05 §5.2),
	// mirroring the memory backend.
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, payload FROM items WHERE thread_id=? AND seq>=? AND seq<=? AND superseded_by IS NULL AND id!=?`,
		threadID, from, to, compactionID)
	if err != nil {
		return errx.Wrap(errx.KindInternal, "mark superseded", err)
	}
	var ids []string
	for rows.Next() {
		var id, payload string
		if err := rows.Scan(&id, &payload); err != nil {
			rows.Close()
			return errx.Wrap(errx.KindInternal, "mark superseded", err)
		}
		var m map[string]any
		_ = json.Unmarshal([]byte(payload), &m)
		if pinned, _ := m["pinned"].(bool); pinned {
			continue
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return errx.Wrap(errx.KindInternal, "mark superseded", err)
	}
	if len(ids) == 0 {
		return nil
	}
	q := "UPDATE items SET superseded_by=? WHERE id IN (" + placeholders(len(ids)) + ")"
	args := make([]any, 0, len(ids)+1)
	args = append(args, compactionID)
	for _, id := range ids {
		args = append(args, id)
	}
	if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
		return errx.Wrap(errx.KindInternal, "mark superseded", err)
	}
	return nil
}

// placeholders renders "(?,?,...)" value lists for IN clauses.
func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func (s *sqliteStore) RevertCompaction(ctx context.Context, compactionID string) ([]ItemSeed, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, errx.Wrap(errx.KindInternal, "begin", err)
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, "UPDATE items SET superseded_by=NULL WHERE superseded_by=?", compactionID)
	if err != nil {
		return nil, errx.Wrap(errx.KindInternal, "revert", err)
	}
	// load compaction payload, set reverted=true (only allowed terminal mutation)
	var payload string
	var threadID string
	err = tx.QueryRowContext(ctx, "SELECT payload, thread_id FROM items WHERE id=?", compactionID).Scan(&payload, &threadID)
	if err == sql.ErrNoRows {
		return nil, errx.NotFound("compaction not found: " + compactionID)
	}
	if err != nil {
		return nil, errx.Wrap(errx.KindInternal, "load compaction", err)
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(payload), &m)
	if m == nil {
		m = map[string]any{}
	}
	m["reverted"] = true
	nb, _ := json.Marshal(m)
	_, err = tx.ExecContext(ctx, "UPDATE items SET payload=? WHERE id=?", string(nb), compactionID)
	if err != nil {
		return nil, errx.Wrap(errx.KindInternal, "mark reverted", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, errx.Wrap(errx.KindInternal, "commit", err)
	}
	return []ItemSeed{{ThreadID: threadID, Kind: domain.KindNotice, Origin: domain.OriginSystem, Payload: map[string]any{"level": "info", "text": "compaction reverted: " + compactionID}}}, nil
}

func (s *sqliteStore) ListItems(ctx context.Context, threadID string, afterSeq int64, limit int) ([]domain.Item, error) {
	if limit <= 0 || limit > 2000 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT id,thread_id,seq,turn_id,kind,origin,model_role,vis,status,superseded_by,anchor_seq,anchor_after,payload,provider_data,created_at FROM items WHERE thread_id=? AND seq>? ORDER BY seq ASC LIMIT ?",
		threadID, afterSeq, limit)
	if err != nil {
		return nil, errx.Wrap(errx.KindInternal, "list items", err)
	}
	defer rows.Close()
	var out []domain.Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, errx.Wrap(errx.KindInternal, "scan item", err)
		}
		out = append(out, it)
	}
	return out, nil
}

func (s *sqliteStore) SearchItems(ctx context.Context, query string, projectID *string, limit int) ([]Hit, error) {
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	var rows *sql.Rows
	var err error
	if projectID != nil {
		rows, err = s.db.QueryContext(ctx,
			`SELECT f.thread_id, f.seq, f.kind, f.text FROM items_fts f
			 JOIN threads t ON t.id=f.thread_id
			 WHERE items_fts MATCH ? AND t.project_id=? LIMIT ?`,
			ftsQuery(query), *projectID, limit)
	} else {
		rows, err = s.db.QueryContext(ctx,
			"SELECT thread_id, seq, kind, text FROM items_fts WHERE items_fts MATCH ? LIMIT ?",
			ftsQuery(query), limit)
	}
	if err != nil {
		return nil, errx.Wrap(errx.KindInternal, "fts", err)
	}
	defer rows.Close()
	var out []Hit
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.ThreadID, &h.Seq, &h.Kind, &h.Text); err != nil {
			return nil, errx.Wrap(errx.KindInternal, "scan hit", err)
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *sqliteStore) CASApproval(ctx context.Context, id, fromStatus, toStatus string, resp any) (bool, error) {
	r := canon(resp)
	res, err := s.db.ExecContext(ctx,
		"UPDATE approvals SET status=?, response=?, resolved_at=? WHERE id=? AND status=?",
		toStatus, r, nowMs(), id, fromStatus)
	if err != nil {
		return false, errx.Wrap(errx.KindInternal, "cas approval", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *sqliteStore) AddUsage(ctx context.Context, row UsageRow) error {
	if row.ID == "" {
		row.ID = string(domain.NewID())
	}
	if row.CreatedAt == 0 {
		row.CreatedAt = nowMs()
	}
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO usage(id,thread_id,turn_id,provider,model,in_tok,out_tok,cache_read,cache_write,reasoning_tok,cost_micro,latency_ms,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)",
		row.ID, row.ThreadID, row.TurnID, row.Provider, row.Model, row.InTok, row.OutTok, row.CacheRead, row.CacheWrite, row.ReasoningTok, row.CostMicro, row.LatencyMs, row.CreatedAt)
	if err != nil {
		return errx.Wrap(errx.KindInternal, "add usage", err)
	}
	return nil
}

func (s *sqliteStore) UpsertBlob(ctx context.Context, sha256 string, size int64, mime string) error {
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO blobs(sha256,size,mime,refcount,created_at,updated_at) VALUES(?,?,?,?,?,?) ON CONFLICT(sha256) DO UPDATE SET size=excluded.size, mime=excluded.mime, updated_at=excluded.updated_at",
		sha256, size, mime, 0, nowMs(), nowMs())
	return err
}

func (s *sqliteStore) BlobRef(ctx context.Context, sha256 string, delta int) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO blobs(sha256,size,mime,refcount,created_at,updated_at) VALUES(?,0,'',?,?,?)
		 ON CONFLICT(sha256) DO UPDATE SET refcount=refcount+excluded.refcount, updated_at=excluded.updated_at`,
		sha256, delta, nowMs(), nowMs())
	if err != nil {
		return errx.Wrap(errx.KindInternal, "blob ref", err)
	}
	return nil
}

func (s *sqliteStore) RecoverInterrupted(ctx context.Context) ([]ItemSeed, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, thread_id FROM items WHERE status='in_progress'")
	if err != nil {
		return nil, errx.Wrap(errx.KindInternal, "recover query", err)
	}
	defer rows.Close()
	type ref struct{ id, thread string }
	var found []ref
	for rows.Next() {
		var r ref
		_ = rows.Scan(&r.id, &r.thread)
		found = append(found, r)
	}
	rows.Close()
	if len(found) == 0 {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.db.ExecContext(ctx, "UPDATE items SET status='interrupted' WHERE status='in_progress'")
	if err != nil {
		return nil, errx.Wrap(errx.KindInternal, "recover update", err)
	}
	// find orphan tool_calls and synthesize seeds
	var seeds []ItemSeed
	for _, r := range found {
		var kind string
		_ = s.db.QueryRowContext(ctx, "SELECT kind FROM items WHERE id=?", r.id).Scan(&kind)
		if kind == domain.KindToolCall {
			var payload string
			_ = s.db.QueryRowContext(ctx, "SELECT payload FROM items WHERE id=?", r.id).Scan(&payload)
			var m map[string]any
			_ = json.Unmarshal([]byte(payload), &m)
			callID, _ := m["call_id"].(string)
			name, _ := m["name"].(string)
			seeds = append(seeds, ItemSeed{
				ThreadID: r.thread,
				Kind:     domain.KindToolResult,
				Origin:   domain.OriginTool,
				Payload:  map[string]any{"call_id": callID, "name": name, "ok": false, "text": "", "error": "interrupted"},
			})
		}
	}
	return seeds, nil
}
