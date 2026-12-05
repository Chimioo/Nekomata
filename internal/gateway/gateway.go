package gateway

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"nekomata/api"
	"nekomata/internal/obs"
)

// Server routes NMP methods to the CoreService.
type Server struct {
	core      api.CoreService
	mu        sync.Mutex
	sessions  map[string]string
	subs      map[string]string // connID -> attached threadID
	local     bool              // loopback bearer: transport identity (Plan 14 §1)
	scopes    map[string]Scope  // connID -> granted scope
	presence  map[string]map[string]int64
	Audit     func(rec map[string]any)
	Now       func() int64
	approvals *Approvals
	Pair      *PairManager
	Version   string
	Features  []string
	Sandbox   string
	// OnEvent forwards events to attached connections (set by ServeConn).
	OnEvent func(connID, method string, params map[string]any)
	conns   sync.Map // connID -> *connState
	// RateLimit is the per-connection method budget per minute (remote only).
	RateLimit int
	metrics   *obs.Metrics
	// bootstrapToken gates loopback UI authentication (M5 Keystore custody,
	// see bootstrap.go). Empty disables the check.
	bootstrapToken string
	// bootstrapped tracks connIDs that presented the token at initialize.
	bootstrapped map[string]bool
	// LocalRun executes executor/run on this machine (Plan 14 §5 P3).
	// Nil keeps the method closed (serve --executor-run sets it to the
	// local executor). Plain func field: no new package dependency.
	LocalRun func(ctx context.Context, command, cwd string, env []string, timeout time.Duration) (stdout, stderr string, exitCode int, err error)
}

func New(core api.CoreService) *Server {
	s := &Server{
		core: core, sessions: map[string]string{}, subs: map[string]string{},
		scopes: map[string]Scope{}, presence: map[string]map[string]int64{},
		approvals: NewApprovals(), local: true, Now: nowMs,
		Version: api.BinVersion, Features: []string{"memory", "relay", "mcpApps"}, Sandbox: "none",
		RateLimit: 60, metrics: obs.NewMetrics(),
	}
	s.approvals.OnPersist = func(a Approval) {
		if core == nil {
			return
		}
		_ = core.CreateApproval(a.ID, a.ThreadID, a.Tool, a.Kind, a.Request)
	}
	s.approvals.OnResolve = func(a Approval) {
		if core == nil {
			return
		}
		_, _ = core.CASApproval(a.ID, "pending", a.Status, a.Response)
	}
	if ac, ok := core.(api.AdvancedCore); ok {
		s.approvals.OnPersistElicit = func(e Elicit) { _ = ac.CreateElicitationWithID(e.ID, e.ThreadID, e.Schema, e.Prompt) }
		s.approvals.OnResolveElicit = func(e Elicit) { _ = ac.ResolveElicitation(e.ID, e.Response) }
	}
	return s
}

func nowMs() int64 { return time.Now().UTC().UnixMilli() }

func NewRemote(core api.CoreService) *Server {
	s := New(core)
	s.local = false
	return s
}

func (s *Server) SetScope(connID string, sc Scope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scopes[connID] = sc
}

func (s *Server) connScope(connID string) Scope {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sc, ok := s.scopes[connID]; ok {
		return sc
	}
	if s.local {
		return ScopeAdmin
	}
	return ScopeNone
}

func (s *Server) audit(rec map[string]any) {
	if s.Audit != nil {
		s.Audit(rec)
	}
}

func (s *Server) advanced() (api.AdvancedCore, bool) {
	ac, ok := s.core.(api.AdvancedCore)
	return ac, ok
}

// ensureTrustApproval returns a live workspace-trust request for projectID.
// Trust is project-scoped (thread_id ""), so a UI that mounts its event
// subscription after thread/create would otherwise never see the request and
// stay in read-only mode forever. Reusing the pending request makes both
// thread/create and thread/attach able to surface the same approval.
func (s *Server) ensureTrustApproval(projectID string) (approvalID, fingerprint string, trusted bool) {
	if projectID == "" {
		projectID = "default"
	}
	ac, ok := s.advanced()
	if !ok {
		return "", "", true
	}
	trusted, fingerprint, _ = ac.TrustStatus(projectID)
	if trusted {
		return "", fingerprint, true
	}
	if id := s.approvals.FindPendingIDFor("trust", projectID); id != "" {
		return id, fingerprint, false
	}
	id := s.approvals.Request("", "trust", "trust", map[string]any{
		"project_id": projectID, "fingerprint": fingerprint,
	})
	return id, fingerprint, false
}

// Metrics returns the in-process call/event aggregates (Plan 15 §1;
// surfaced read-only via system/info).
func (s *Server) Metrics() map[string]any {
	return s.metrics.Snapshot()
}

func (s *Server) Dispatch(ctx context.Context, connID string, req api.Request) (any, *api.RPCError) {
	start := time.Now()
	if rpcErr := s.checkBootstrap(connID, req); rpcErr != nil {
		s.audit(map[string]any{"method": req.Method, "conn": connID, "ok": false, "error": "bootstrap", "latency_ms": time.Since(start).Milliseconds()})
		s.metrics.RecordCall(req.Method, 0, true)
		return nil, rpcErr
	}
	if !authorize(s.connScope(connID), req.Method) {
		s.audit(map[string]any{"method": req.Method, "conn": connID, "ok": false, "error": "scope", "latency_ms": time.Since(start).Milliseconds()})
		s.metrics.RecordCall(req.Method, 0, true)
		return nil, api.NewError(api.CodeScope, "scope denied: "+req.Method, "scope", false)
	}
	res, rpcErr := s.dispatchInner(ctx, connID, req)
	ok := rpcErr == nil
	latMs := time.Since(start).Milliseconds()
	rec := map[string]any{"method": req.Method, "conn": connID, "ok": ok, "latency_ms": latMs}
	// Secret-bearing params are never logged in full (write-only secrets); an
	// initialize carrying a bootstrap token is excluded for the same reason
	// (the token lives in memory only — obs.Redact masks the key anywhere
	// else as defense in depth). The sensitive list is part of the shared
	// method contract in api/methods.go.
	if !api.IsSensitiveMethod(req.Method) {
		if len(req.Params) > 0 && pstr(params(req), "bootstrap_token") == "" {
			if b, err := json.Marshal(req.Params); err == nil {
				rec["params"] = obs.Redact(string(b))
			}
		}
	}
	s.audit(rec)
	s.metrics.RecordCall(req.Method, latMs, !ok)
	return res, rpcErr
}

func params(req api.Request) map[string]any {
	if req.Params == nil {
		return map[string]any{}
	}
	return req.Params
}

func pstr(p map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := p[k].(string); ok {
			return v
		}
	}
	return ""
}

func pint(p map[string]any, keys ...string) int64 {
	for _, k := range keys {
		switch v := p[k].(type) {
		case float64:
			return int64(v)
		case int64:
			return v
		case int:
			return int64(v)
		}
	}
	return 0
}

func pbool(p map[string]any, keys ...string) bool {
	for _, k := range keys {
		if v, ok := p[k].(bool); ok {
			return v
		}
	}
	return false
}

func pmap(p map[string]any, keys ...string) map[string]any {
	for _, key := range keys {
		if v, ok := p[key].(map[string]any); ok {
			return v
		}
	}
	return map[string]any{}
}

func pstrs(p map[string]any, key string) []string {
	arr, _ := p[key].([]any)
	var out []string
	for _, x := range arr {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	if ss, ok := p[key].([]string); ok {
		return ss
	}
	return out
}

func (s *Server) dispatchInner(ctx context.Context, connID string, req api.Request) (any, *api.RPCError) {
	p := params(req)
	ac, adv := s.advanced()
	switch {
	case req.Method == "initialize" || strings.HasPrefix(req.Method, "authenticate"):
		return s.dispatchAuth(ctx, connID, req, p, ac, adv)
	case strings.HasPrefix(req.Method, "thread/"):
		return s.dispatchThread(ctx, connID, req, p, ac, adv)
	case strings.HasPrefix(req.Method, "turn/"):
		return s.dispatchTurn(ctx, connID, req, p, ac, adv)
	case strings.HasPrefix(req.Method, "approval/") || strings.HasPrefix(req.Method, "elicit/"):
		return s.dispatchApproval(ctx, connID, req, p, ac, adv)
	case strings.HasPrefix(req.Method, "config/"):
		return s.dispatchConfig(ctx, connID, req, p, ac, adv)
	case strings.HasPrefix(req.Method, "provider/"):
		return s.dispatchProvider(ctx, connID, req, p, ac, adv)
	case strings.HasPrefix(req.Method, "mcp/"):
		return s.dispatchMCP(ctx, connID, req, p, ac, adv)
	case strings.HasPrefix(req.Method, "skill/") || strings.HasPrefix(req.Method, "hook/"):
		return s.dispatchSkillHook(ctx, connID, req, p, ac, adv)
	case strings.HasPrefix(req.Method, "memory/"):
		return s.dispatchMemory(ctx, connID, req, p, ac, adv)
	case strings.HasPrefix(req.Method, "fs/") || strings.HasPrefix(req.Method, "blob/"):
		return s.dispatchFiles(ctx, connID, req, p, ac, adv)
	case strings.HasPrefix(req.Method, "workspace/"):
		return s.dispatchWorkspace(ctx, connID, req, p, ac, adv)
	case strings.HasPrefix(req.Method, "device/"):
		return s.dispatchDevice(ctx, connID, req, p, ac, adv)
	case strings.HasPrefix(req.Method, "system/"):
		return s.dispatchSystem(ctx, connID, req, p, ac, adv)
	case strings.HasPrefix(req.Method, "executor/"):
		return s.dispatchExecutor(ctx, connID, req, p, ac, adv)
	}
	return unknownMethod(req.Method)
}

// unknownMethod is the -32601 path shared by the router and per-domain handlers.
func unknownMethod(method string) (any, *api.RPCError) {
	return nil, api.NewError(api.CodeBadMethod, "unknown method: "+method, "invalid_config", false)
}

func attachments(p map[string]any) []map[string]any {
	arr, _ := p["attachments"].([]any)
	var out []map[string]any
	for _, x := range arr {
		if m, ok := x.(map[string]any); ok {
			out = append(out, m)
		}
	}
	if mm, ok := p["attachments"].([]map[string]any); ok {
		return mm
	}
	return out
}

func intOrDefault(v int64, d int) int {
	if v <= 0 {
		return d
	}
	return int(v)
}

func unsupported() (any, *api.RPCError) {
	return nil, api.NewError(api.CodeBadMethod, "method not supported by this core", "invalid_config", false)
}

func toRPC(err error) *api.RPCError {
	if err == nil {
		return nil
	}
	msg := err.Error()
	kind := "internal"
	if i := strings.Index(msg, ":"); i > 0 {
		prefix := msg[:i]
		switch prefix {
		case "auth", "scope", "not_found", "conflict", "rate_limited", "provider",
			"invalid_config", "context_overflow", "overloaded", "content_filter", "network", "cancelled", "internal":
			kind = prefix
			msg = strings.TrimSpace(msg[i+1:])
		}
	}
	if strings.HasPrefix(msg, "unsupported:") {
		kind = "invalid_config"
	}
	m := api.MapKind(kind, false)
	return api.NewError(m.Code, msg, m.DataKind, m.Retryable)
}

// SubscribeThread records that connID wants events for threadID.
func (s *Server) SubscribeThread(connID, threadID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.subs == nil {
		s.subs = map[string]string{}
	}
	s.subs[connID] = threadID
	if s.presence[threadID] == nil {
		s.presence[threadID] = map[string]int64{}
	}
	s.presence[threadID][connID] = nowMs()
}

func (s *Server) IsSubscribed(connID, threadID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.subs[connID] == threadID
}

func (s *Server) RemoveConn(connID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	threadID := s.subs[connID]
	delete(s.subs, connID)
	delete(s.sessions, connID)
	delete(s.scopes, connID)
	delete(s.bootstrapped, connID)
	if threadID != "" {
		delete(s.presence[threadID], connID)
	}
}

// Presence returns active connection IDs for a thread (Plan 01 §5).
func (s *Server) Presence(threadID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.presence[threadID]
	out := make([]string, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Broadcast sends a server event to one attached connection.
func (s *Server) Broadcast(connID, method string, params map[string]any) {
	if s.OnEvent != nil {
		s.OnEvent(connID, method, params)
	}
}

var _ = json.Marshal
