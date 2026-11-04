//go:build !nosqlite

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"nekomata/internal/domain"
	"nekomata/internal/errx"
)

func scanTurn(row interface{ Scan(dest ...any) error }) (Turn, error) {
	var t Turn
	var ended, seqStart, seqEnd sql.NullInt64
	if err := row.Scan(&t.ID, &t.ThreadID, &seqStart, &seqEnd, &t.Status, &t.Step, &t.StartedAt, &ended); err != nil {
		return t, err
	}
	if ended.Valid {
		v := ended.Int64
		t.EndedAt = &v
	}
	if seqStart.Valid {
		v := seqStart.Int64
		t.SeqStart = &v
	}
	if seqEnd.Valid {
		v := seqEnd.Int64
		t.SeqEnd = &v
	}
	return t, nil
}

func (s *sqliteStore) CreateTurn(ctx context.Context, t Turn) error {
	if t.ID == "" {
		return errx.InvalidConfig("turn.id required")
	}
	switch t.Status {
	case "", "running", "completed", "failed", "cancelled", "interrupted":
	default:
		return errx.InvalidConfig("invalid turn status: " + t.Status)
	}
	if t.Status == "" {
		t.Status = "running"
	}
	if t.StartedAt == 0 {
		t.StartedAt = nowMs()
	}
	var threadExists int
	if err := s.db.QueryRowContext(ctx, "SELECT 1 FROM threads WHERE id=?", t.ThreadID).Scan(&threadExists); err == sql.ErrNoRows {
		return errx.NotFound("thread not found: " + t.ThreadID)
	} else if err != nil {
		return errx.Wrap(errx.KindInternal, "check thread", err)
	}
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO turns(id,thread_id,seq_start,seq_end,status,step,created_at,ended_at) VALUES(?,?,?,?,?,?,?,?)",
		t.ID, t.ThreadID, t.SeqStart, t.SeqEnd, t.Status, t.Step, t.StartedAt, t.EndedAt)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "PRIMARY") {
			return errx.Conflict("turn exists: " + t.ID)
		}
		return errx.Wrap(errx.KindInternal, "create turn", err)
	}
	return nil
}

func (s *sqliteStore) UpdateTurn(ctx context.Context, id string, mut func(*Turn) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errx.Wrap(errx.KindInternal, "begin", err)
	}
	defer tx.Rollback()
	t, err := scanTurn(tx.QueryRowContext(ctx,
		"SELECT id,thread_id,seq_start,seq_end,status,step,created_at,ended_at FROM turns WHERE id=?", id))
	if err == sql.ErrNoRows {
		return errx.NotFound("turn not found: " + id)
	}
	if err != nil {
		return errx.Wrap(errx.KindInternal, "load turn", err)
	}
	if err := mut(&t); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		"UPDATE turns SET seq_start=?,seq_end=?,status=?,step=?,ended_at=? WHERE id=?",
		t.SeqStart, t.SeqEnd, t.Status, t.Step, t.EndedAt, id)
	if err != nil {
		return errx.Wrap(errx.KindInternal, "update turn", err)
	}
	return tx.Commit()
}

func (s *sqliteStore) GetTurn(ctx context.Context, id string) (Turn, error) {
	t, err := scanTurn(s.db.QueryRowContext(ctx,
		"SELECT id,thread_id,seq_start,seq_end,status,step,created_at,ended_at FROM turns WHERE id=?", id))
	if err == sql.ErrNoRows {
		return Turn{}, errx.NotFound("turn not found: " + id)
	}
	if err != nil {
		return Turn{}, errx.Wrap(errx.KindInternal, "get turn", err)
	}
	return t, nil
}

func (s *sqliteStore) ListTurns(ctx context.Context, threadID string) ([]Turn, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT id,thread_id,seq_start,seq_end,status,step,created_at,ended_at FROM turns WHERE thread_id=? ORDER BY created_at ASC", threadID)
	if err != nil {
		return nil, errx.Wrap(errx.KindInternal, "list turns", err)
	}
	defer rows.Close()
	var out []Turn
	for rows.Next() {
		t, err := scanTurn(rows)
		if err != nil {
			return nil, errx.Wrap(errx.KindInternal, "scan turn", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *sqliteStore) CreateElicitation(ctx context.Context, e Elicitation) error {
	if e.ID == "" {
		return errx.InvalidConfig("elicitation.id required")
	}
	if e.CreatedAt == 0 {
		e.CreatedAt = nowMs()
	}
	if e.Status == "" {
		e.Status = "pending"
	}
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO elicitations(id,thread_id,schema_json,prompt,status,response,created_at,resolved_at) VALUES(?,?,?,?,?,?,?,?)",
		e.ID, nullable(e.ThreadID), canon(e.Schema), e.Prompt, e.Status, canon(e.Response), e.CreatedAt, nil)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "PRIMARY") {
			return errx.Conflict("elicitation exists: " + e.ID)
		}
		return errx.Wrap(errx.KindInternal, "create elicitation", err)
	}
	return nil
}

func (s *sqliteStore) ResolveElicitation(ctx context.Context, id string, resp any) error {
	res, err := s.db.ExecContext(ctx,
		"UPDATE elicitations SET status='answered', response=?, resolved_at=? WHERE id=? AND status='pending'",
		canon(resp), nowMs(), id)
	if err != nil {
		return errx.Wrap(errx.KindInternal, "resolve elicitation", err)
	}
	n, _ := res.RowsAffected()
	if n == 1 {
		return nil
	}
	var status string
	if err := s.db.QueryRowContext(ctx, "SELECT status FROM elicitations WHERE id=?", id).Scan(&status); err == sql.ErrNoRows {
		return errx.NotFound("elicitation not found: " + id)
	}
	return errx.Conflict("elicitation already resolved: " + id)
}

func scanElicitation(row interface{ Scan(dest ...any) error }) (Elicitation, error) {
	var e Elicitation
	var threadID, schemaJSON, response sql.NullString
	var resolvedAt sql.NullInt64
	if err := row.Scan(&e.ID, &threadID, &schemaJSON, &e.Prompt, &e.Status, &response, &e.CreatedAt, &resolvedAt); err != nil {
		return e, err
	}
	if threadID.Valid {
		e.ThreadID = threadID.String
	}
	if schemaJSON.Valid && schemaJSON.String != "" {
		_ = json.Unmarshal([]byte(schemaJSON.String), &e.Schema)
	}
	if response.Valid && response.String != "" {
		_ = json.Unmarshal([]byte(response.String), &e.Response)
	}
	if resolvedAt.Valid {
		v := resolvedAt.Int64
		e.ResolvedAt = &v
	}
	return e, nil
}

func (s *sqliteStore) GetElicitation(ctx context.Context, id string) (Elicitation, error) {
	e, err := scanElicitation(s.db.QueryRowContext(ctx,
		"SELECT id,thread_id,schema_json,prompt,status,response,created_at,resolved_at FROM elicitations WHERE id=?", id))
	if err == sql.ErrNoRows {
		return Elicitation{}, errx.NotFound("elicitation not found: " + id)
	}
	if err != nil {
		return Elicitation{}, errx.Wrap(errx.KindInternal, "get elicitation", err)
	}
	return e, nil
}

func (s *sqliteStore) ListPendingElicitations(ctx context.Context, threadID string) ([]Elicitation, error) {
	q := "SELECT id,thread_id,schema_json,prompt,status,response,created_at,resolved_at FROM elicitations WHERE status='pending'"
	args := []any{}
	if threadID != "" {
		q += " AND thread_id=?"
		args = append(args, threadID)
	}
	q += " ORDER BY created_at ASC"
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, errx.Wrap(errx.KindInternal, "list elicitations", err)
	}
	defer rows.Close()
	var out []Elicitation
	for rows.Next() {
		e, err := scanElicitation(rows)
		if err != nil {
			return nil, errx.Wrap(errx.KindInternal, "scan elicitation", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *sqliteStore) CreateApproval(ctx context.Context, id, threadID string, tool, kind string, req any) error {
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO approvals(id,thread_id,tool,kind,request,status,created_at) VALUES(?,?,?,?,?,?,?)",
		id, nullable(threadID), tool, orDefault(kind, "tool"), canon(req), "pending", nowMs())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "PRIMARY") {
			return errx.Conflict("approval exists: " + id)
		}
		return errx.Wrap(errx.KindInternal, "create approval", err)
	}
	return nil
}

func scanApproval(row interface{ Scan(dest ...any) error }) (ApprovalRow, error) {
	var a ApprovalRow
	var threadID, request, response, winner sql.NullString
	var resolvedAt sql.NullInt64
	if err := row.Scan(&a.ID, &threadID, &a.Tool, &a.Kind, &request, &a.Status, &response, &a.CreatedAt, &resolvedAt, &winner); err != nil {
		return a, err
	}
	if threadID.Valid {
		a.ThreadID = threadID.String
	}
	if request.Valid && request.String != "" {
		_ = json.Unmarshal([]byte(request.String), &a.Request)
	}
	if response.Valid && response.String != "" {
		_ = json.Unmarshal([]byte(response.String), &a.Response)
	}
	if resolvedAt.Valid {
		a.ResolvedAt = resolvedAt.Int64
	}
	if winner.Valid {
		a.Winner = winner.String
	}
	return a, nil
}

func (s *sqliteStore) GetApproval(ctx context.Context, id string) (ApprovalRow, error) {
	a, err := scanApproval(s.db.QueryRowContext(ctx,
		"SELECT id,thread_id,tool,kind,request,status,response,created_at,resolved_at,winner_device FROM approvals WHERE id=?", id))
	if err == sql.ErrNoRows {
		return ApprovalRow{}, errx.NotFound("approval not found: " + id)
	}
	if err != nil {
		return ApprovalRow{}, errx.Wrap(errx.KindInternal, "get approval", err)
	}
	return a, nil
}

func (s *sqliteStore) ListApprovals(ctx context.Context, threadID, status string, limit int) ([]ApprovalRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	q := "SELECT id,thread_id,tool,kind,request,status,response,created_at,resolved_at,winner_device FROM approvals WHERE 1=1"
	args := []any{}
	if threadID != "" {
		q += " AND thread_id=?"
		args = append(args, threadID)
	}
	if status != "" {
		q += " AND status=?"
		args = append(args, status)
	}
	q += " ORDER BY created_at ASC LIMIT ?"
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, errx.Wrap(errx.KindInternal, "list approvals", err)
	}
	defer rows.Close()
	var out []ApprovalRow
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, errx.Wrap(errx.KindInternal, "scan approval", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *sqliteStore) ListUsage(ctx context.Context, threadID string, limit int) ([]UsageRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	q := "SELECT id,thread_id,turn_id,provider,model,in_tok,out_tok,cache_read,cache_write,reasoning_tok,cost_micro,latency_ms,created_at FROM usage"
	args := []any{}
	if threadID != "" {
		q += " WHERE thread_id=?"
		args = append(args, threadID)
	}
	q += " ORDER BY created_at DESC LIMIT ?"
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, errx.Wrap(errx.KindInternal, "list usage", err)
	}
	defer rows.Close()
	var out []UsageRow
	for rows.Next() {
		var u UsageRow
		var turnID sql.NullString
		if err := rows.Scan(&u.ID, &u.ThreadID, &turnID, &u.Provider, &u.Model, &u.InTok, &u.OutTok, &u.CacheRead, &u.CacheWrite, &u.ReasoningTok, &u.CostMicro, &u.LatencyMs, &u.CreatedAt); err != nil {
			return nil, errx.Wrap(errx.KindInternal, "scan usage", err)
		}
		if turnID.Valid {
			v := turnID.String
			u.TurnID = &v
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *sqliteStore) UpsertDevice(ctx context.Context, d Device) error {
	if d.ID == "" {
		return errx.InvalidConfig("device.id required")
	}
	if d.CreatedAt == 0 {
		d.CreatedAt = nowMs()
	}
	d.LastSeen = nowMs()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO devices(id,name,pubkey,scopes,created_at,last_seen,revoked) VALUES(?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET name=excluded.name, scopes=excluded.scopes, last_seen=excluded.last_seen`,
		d.ID, d.Name, d.Pubkey, canon(d.Scopes), d.CreatedAt, d.LastSeen, boolInt(d.Revoked))
	if err != nil {
		return errx.Wrap(errx.KindInternal, "upsert device", err)
	}
	return nil
}

func (s *sqliteStore) RevokeDevice(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE devices SET revoked=1 WHERE id=?", id)
	if err != nil {
		return errx.Wrap(errx.KindInternal, "revoke device", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errx.NotFound("device not found: " + id)
	}
	return nil
}

func scanDevice(row interface{ Scan(dest ...any) error }) (Device, error) {
	var d Device
	var scopes string
	var revoked int
	if err := row.Scan(&d.ID, &d.Name, &d.Pubkey, &scopes, &d.CreatedAt, &d.LastSeen, &revoked); err != nil {
		return d, err
	}
	_ = json.Unmarshal([]byte(scopes), &d.Scopes)
	d.Revoked = revoked != 0
	return d, nil
}

func (s *sqliteStore) GetDevice(ctx context.Context, id string) (Device, error) {
	d, err := scanDevice(s.db.QueryRowContext(ctx,
		"SELECT id,name,pubkey,scopes,created_at,last_seen,revoked FROM devices WHERE id=?", id))
	if err == sql.ErrNoRows {
		return Device{}, errx.NotFound("device not found: " + id)
	}
	if err != nil {
		return Device{}, errx.Wrap(errx.KindInternal, "get device", err)
	}
	return d, nil
}

func (s *sqliteStore) ListDevices(ctx context.Context) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT id,name,pubkey,scopes,created_at,last_seen,revoked FROM devices ORDER BY created_at ASC")
	if err != nil {
		return nil, errx.Wrap(errx.KindInternal, "list devices", err)
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, errx.Wrap(errx.KindInternal, "scan device", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *sqliteStore) SetTrust(ctx context.Context, t TrustRec) error {
	if t.ProjectID == "" {
		return errx.InvalidConfig("trust.project_id required")
	}
	if t.At == 0 {
		t.At = nowMs()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO trust(project_id,fingerprint,decided_by,decided_at) VALUES(?,?,?,?)
		 ON CONFLICT(project_id) DO UPDATE SET fingerprint=excluded.fingerprint, decided_by=excluded.decided_by, decided_at=excluded.decided_at`,
		t.ProjectID, t.Fingerprint, t.DecidedBy, t.At)
	if err != nil {
		return errx.Wrap(errx.KindInternal, "set trust", err)
	}
	return nil
}

func (s *sqliteStore) GetTrust(ctx context.Context, projectID string) (TrustRec, error) {
	var t TrustRec
	err := s.db.QueryRowContext(ctx,
		"SELECT project_id,fingerprint,decided_by,decided_at FROM trust WHERE project_id=?", projectID).
		Scan(&t.ProjectID, &t.Fingerprint, &t.DecidedBy, &t.At)
	if err == sql.ErrNoRows {
		return TrustRec{}, errx.NotFound("trust not found: " + projectID)
	}
	if err != nil {
		return TrustRec{}, errx.Wrap(errx.KindInternal, "get trust", err)
	}
	return t, nil
}

func (s *sqliteStore) PutMemory(ctx context.Context, m MemoryEntry) (MemoryEntry, error) {
	if err := validateMemory(&m); err != nil {
		return MemoryEntry{}, err
	}
	if m.ID == "" {
		m.ID = string(domain.NewID())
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
	var scopeID any
	if m.ScopeID != nil {
		scopeID = *m.ScopeID
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO memories(id,scope,scope_id,kind,content,tags,source,status,supersedes,pinned,created_at,updated_at,last_used_at,use_count)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,NULL,0)
		 ON CONFLICT(id) DO UPDATE SET scope=excluded.scope, scope_id=excluded.scope_id, kind=excluded.kind,
		 content=excluded.content, tags=excluded.tags, source=excluded.source, status=excluded.status,
		 supersedes=excluded.supersedes, pinned=excluded.pinned, updated_at=excluded.updated_at`,
		m.ID, m.Scope, scopeID, m.Kind, m.Content, canon(m.Tags), canon(m.Source), m.Status, m.Supersedes, boolInt(m.Pinned), m.CreatedAt, m.UpdatedAt)
	if err != nil {
		return MemoryEntry{}, errx.Wrap(errx.KindInternal, "put memory", err)
	}
	s.syncMemoryFTS(ctx, m)
	return m, nil
}

func validateMemory(m *MemoryEntry) error {
	switch m.Scope {
	case "global":
		if m.ScopeID != nil && *m.ScopeID != "" {
			return errx.InvalidConfig("global scope_id must be NULL")
		}
		m.ScopeID = nil
	case "project", "session":
		if m.ScopeID == nil || *m.ScopeID == "" {
			return errx.InvalidConfig("scope_id required for " + m.Scope)
		}
	default:
		return errx.InvalidConfig("invalid memory scope: " + m.Scope)
	}
	return nil
}

func (s *sqliteStore) syncMemoryFTS(ctx context.Context, m MemoryEntry) {
	_, _ = s.db.ExecContext(ctx, "DELETE FROM memories_fts WHERE id=?", m.ID)
	if m.Status == "active" || m.Status == "inbox" {
		var scopeID any
		if m.ScopeID != nil {
			scopeID = *m.ScopeID
		}
		_, _ = s.db.ExecContext(ctx,
			"INSERT INTO memories_fts(id,scope,scope_id,content) VALUES(?,?,?,?)",
			m.ID, m.Scope, scopeID, m.Content)
	}
}

func scanMemory(row interface{ Scan(dest ...any) error }) (MemoryEntry, error) {
	var m MemoryEntry
	var scopeID, supersedes sql.NullString
	var tags, source string
	var pinned int
	var lastUsed sql.NullInt64
	if err := row.Scan(&m.ID, &m.Scope, &scopeID, &m.Kind, &m.Content, &tags, &source, &m.Status, &supersedes, &pinned, &m.CreatedAt, &m.UpdatedAt, &lastUsed, &m.UseCount); err != nil {
		return m, err
	}
	if lastUsed.Valid {
		v := lastUsed.Int64
		m.LastUsedAt = &v
	}
	if scopeID.Valid {
		v := scopeID.String
		m.ScopeID = &v
	}
	if supersedes.Valid {
		v := supersedes.String
		m.Supersedes = &v
	}
	_ = json.Unmarshal([]byte(tags), &m.Tags)
	if m.Tags == nil {
		m.Tags = []string{}
	}
	_ = json.Unmarshal([]byte(source), &m.Source)
	if m.Source == nil {
		m.Source = map[string]any{}
	}
	m.Pinned = pinned != 0
	return m, nil
}

const memoryCols = "id,scope,scope_id,kind,content,tags,source,status,supersedes,pinned,created_at,updated_at,last_used_at,use_count"

func (s *sqliteStore) ListMemories(ctx context.Context, scope, scopeID string, limit int) ([]MemoryEntry, error) {
	q := "SELECT " + memoryCols + " FROM memories WHERE status != 'superseded'"
	args := []any{}
	if scope != "" {
		q += " AND scope=?"
		args = append(args, scope)
	}
	if scopeID != "" {
		q += " AND scope_id=?"
		args = append(args, scopeID)
	} else if scope == "global" {
		q += " AND scope_id IS NULL"
	}
	q += " ORDER BY pinned DESC, updated_at DESC"
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, errx.Wrap(errx.KindInternal, "list memories", err)
	}
	defer rows.Close()
	var out []MemoryEntry
	for rows.Next() {
		m, err := scanMemory(rows)
		if err != nil {
			return nil, errx.Wrap(errx.KindInternal, "scan memory", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *sqliteStore) UpdateMemory(ctx context.Context, id string, mut func(*MemoryEntry) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errx.Wrap(errx.KindInternal, "begin", err)
	}
	defer tx.Rollback()
	m, err := scanMemory(tx.QueryRowContext(ctx, "SELECT "+memoryCols+" FROM memories WHERE id=?", id))
	if err == sql.ErrNoRows {
		return errx.NotFound("memory not found: " + id)
	}
	if err != nil {
		return errx.Wrap(errx.KindInternal, "load memory", err)
	}
	if err := mut(&m); err != nil {
		return err
	}
	if err := validateMemory(&m); err != nil {
		return err
	}
	m.UpdatedAt = nowMs()
	var scopeID any
	if m.ScopeID != nil {
		scopeID = *m.ScopeID
	}
	_, err = tx.ExecContext(ctx,
		"UPDATE memories SET scope=?,scope_id=?,kind=?,content=?,tags=?,source=?,status=?,supersedes=?,pinned=?,updated_at=?,last_used_at=?,use_count=? WHERE id=?",
		m.Scope, scopeID, m.Kind, m.Content, canon(m.Tags), canon(m.Source), m.Status, m.Supersedes, boolInt(m.Pinned), m.UpdatedAt, m.LastUsedAt, m.UseCount, id)
	if err != nil {
		return errx.Wrap(errx.KindInternal, "update memory", err)
	}
	if err := tx.Commit(); err != nil {
		return errx.Wrap(errx.KindInternal, "commit", err)
	}
	s.syncMemoryFTS(ctx, m)
	return nil
}

func (s *sqliteStore) DeleteMemory(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM memories WHERE id=?", id)
	if err != nil {
		return errx.Wrap(errx.KindInternal, "delete memory", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errx.NotFound("memory not found: " + id)
	}
	_, _ = s.db.ExecContext(ctx, "DELETE FROM memories_fts WHERE id=?", id)
	return nil
}

func (s *sqliteStore) SearchMemories(ctx context.Context, scope, scopeID, query string, limit int) ([]MemoryEntry, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	var rows *sql.Rows
	var err error
	base := "SELECT m.id,m.scope,m.scope_id,m.kind,m.content,m.tags,m.source,m.status,m.supersedes,m.pinned,m.created_at,m.updated_at,m.last_used_at,m.use_count FROM memories m"
	where := " WHERE m.status IN ('active','inbox')"
	args := []any{}
	if query != "" {
		base = "SELECT m.id,m.scope,m.scope_id,m.kind,m.content,m.tags,m.source,m.status,m.supersedes,m.pinned,m.created_at,m.updated_at,m.last_used_at,m.use_count FROM memories_fts f JOIN memories m ON m.id=f.id"
		where += " AND memories_fts MATCH ?"
		args = append(args, ftsQuery(query))
	}
	if scope != "" {
		where += " AND m.scope=?"
		args = append(args, scope)
	}
	if scopeID != "" {
		where += " AND m.scope_id=?"
		args = append(args, scopeID)
	} else if scope == "global" {
		where += " AND m.scope_id IS NULL"
	}
	args = append(args, limit)
	rows, err = s.db.QueryContext(ctx, base+where+" ORDER BY m.pinned DESC, m.updated_at DESC LIMIT ?", args...)
	if err != nil {
		return nil, errx.Wrap(errx.KindInternal, "search memories", err)
	}
	defer rows.Close()
	var out []MemoryEntry
	for rows.Next() {
		m, err := scanMemory(rows)
		if err != nil {
			return nil, errx.Wrap(errx.KindInternal, "scan memory", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *sqliteStore) BlobGC(ctx context.Context) (int, error) {
	cutoff := nowMs() - 7*24*60*60*1000
	res, err := s.db.ExecContext(ctx,
		"DELETE FROM blobs WHERE refcount<=0 AND updated_at < ?", cutoff)
	if err != nil {
		return 0, errx.Wrap(errx.KindInternal, "blob gc", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *sqliteStore) Snapshot(ctx context.Context) error {
	return s.Checkpoint(ctx)
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ftsQuery quotes a user query for FTS5 trigram (allows spaces/punctuation).
func ftsQuery(q string) string {
	q = strings.ReplaceAll(q, `"`, `""`)
	return `"` + q + `"`
}

var _ = fmt.Sprint
