package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"runtime"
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
	s.approvals.OnPersist = func(a Approval) { _ = core.CreateApproval(a.ID, a.ThreadID, a.Tool, a.Kind, a.Request) }
	s.approvals.OnResolve = func(a Approval) { _, _ = core.CASApproval(a.ID, "pending", a.Status, a.Response) }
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
	// provider/setSecret params are never logged (write-only secrets); an
	// initialize carrying a bootstrap token is excluded for the same reason
	// (the token lives in memory only — obs.Redact masks the key anywhere
	// else as defense in depth).
	if req.Method != "provider/setSecret" && len(req.Params) > 0 && pstr(params(req), "bootstrap_token") == "" {
		if b, err := json.Marshal(req.Params); err == nil {
			rec["params"] = obs.Redact(string(b))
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
	switch req.Method {
	case "initialize":
		return api.InitializeResult{
			Protocol: api.Protocol,
			Server:   api.ServerInfo{Version: s.Version, Platform: runtime.GOOS + "/" + runtime.GOARCH},
			Capabilities: api.SrvCaps{
				Sandbox: s.Sandbox, Executors: []string{"local"}, Features: s.Features,
			},
			Limits: api.DefaultLimits(),
		}, nil
	case "authenticate/challenge":
		if s.Pair == nil {
			return nil, api.NewError(api.CodeAuth, "pairing unavailable", "auth", false)
		}
		nonce, at, err := s.Pair.Challenge(pstr(p, "device_id"))
		if err != nil {
			return nil, api.NewError(api.CodeAuth, err.Error(), "auth", false)
		}
		return map[string]any{"nonce": nonce, "server_time": at}, nil
	case "authenticate":
		if s.Pair == nil {
			return nil, api.NewError(api.CodeAuth, "pairing unavailable", "auth", false)
		}
		sig, err := base64.RawURLEncoding.DecodeString(pstr(p, "signature"))
		if err != nil {
			return nil, api.NewError(api.CodeAuth, "bad signature encoding", "auth", false)
		}
		scopes, err := s.Pair.Authenticate(pstr(p, "device_id"), pstr(p, "nonce"), sig)
		if err != nil {
			return nil, api.NewError(api.CodeAuth, err.Error(), "auth", false)
		}
		sc := ScopeNone
		for _, name := range scopes {
			if rank(Scope(name)) > rank(sc) {
				sc = Scope(name)
			}
		}
		s.SetScope(connID, sc)
		return map[string]any{"scopes": scopes, "server_time": s.Now()}, nil

	case "thread/create":
		projectID := pstr(p, "project_id")
		th, err := s.core.CreateThread(projectID, pstr(p, "title"))
		if err != nil {
			return nil, toRPC(err)
		}
		if adv {
			if trusted, fp, _ := ac.TrustStatus(projectID); !trusted {
				// First open: request an admin trust confirmation (Plan 04 §5).
				id := s.approvals.Request("", "trust", "trust", map[string]any{
					"project_id": projectID, "fingerprint": fp,
				})
				s.PublishEvent("", "approval/request", map[string]any{
					"approval_id": id, "thread_id": "", "kind": "trust",
					"tool": "trust", "summary": "Confirm workspace trust for " + projectID,
					"fingerprint": fp, "risk": "high",
				})
			}
		}
		return th, nil
	case "thread/list":
		if adv {
			limit := int(pint(p, "limit"))
			if limit <= 0 {
				limit = 50
			}
			ths, next, err := ac.ListThreadsPaged(pstr(p, "project_id"), limit, pstr(p, "cursor"), pbool(p, "archived"))
			if err != nil {
				return nil, toRPC(err)
			}
			return map[string]any{"threads": ths, "next_cursor": next}, nil
		}
		ths, err := s.core.ListThreads(pstr(p, "project_id"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"threads": ths}, nil
	case "thread/read":
		th, items, err := s.core.ReadThread(pstr(p, "thread_id"), pint(p, "after_seq"), intOrDefault(pint(p, "limit"), 200))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"thread": th, "items": items, "last_seq": th.LastSeq}, nil
	case "thread/fork":
		if !adv {
			return unsupported()
		}
		th, err := ac.ForkThread(pstr(p, "thread_id"), pint(p, "at_seq"), pstr(p, "title"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"thread": th}, nil
	case "thread/rename":
		if !adv {
			return unsupported()
		}
		if err := ac.UpdateThreadTitle(pstr(p, "thread_id"), pstr(p, "title")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "thread/archive":
		if !adv {
			return unsupported()
		}
		arch := 0
		if pbool(p, "archived") {
			arch = 1
		}
		if err := ac.ArchiveThread(pstr(p, "thread_id"), arch); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "thread/delete":
		if !adv {
			return unsupported()
		}
		if err := ac.ArchiveThread(pstr(p, "thread_id"), 2); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "thread/search":
		if !adv {
			return unsupported()
		}
		var pid *string
		if v := pstr(p, "project_id"); v != "" {
			pid = &v
		}
		hits, err := ac.SearchThreads(pstr(p, "query"), pid, intOrDefault(pint(p, "limit"), 50))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"hits": hits}, nil
	case "thread/attach":
		threadID := pstr(p, "thread_id")
		afterSeq := pint(p, "after_seq")
		limit := intOrDefault(pint(p, "limit"), 100)
		th, items, err := s.core.ReadThread(threadID, afterSeq, limit+1)
		if err != nil {
			return nil, toRPC(err)
		}
		if afterSeq > th.LastSeq {
			e := api.NewError(api.CodeConflict, "after_seq beyond last_seq", "conflict", false)
			e.Data.Details = map[string]any{"last_seq": th.LastSeq}
			return nil, e
		}
		hasMore := len(items) > limit
		if hasMore {
			items = items[:limit]
		}
		s.mu.Lock()
		s.sessions[connID] = threadID
		s.subs[connID] = threadID
		if s.presence[threadID] == nil {
			s.presence[threadID] = map[string]int64{}
		}
		s.presence[threadID][connID] = nowMs()
		s.mu.Unlock()
		if adv {
			// Replay pending approvals/elicitations across reconnect (Plan 01 §5).
			if list, err := ac.ListApprovals(threadID, "pending", 50); err == nil {
				for _, a := range list {
					s.PublishEvent(threadID, "approval/request", map[string]any{
						"approval_id": a["approval_id"], "thread_id": threadID, "tool": a["tool"],
						"kind": a["kind"], "summary": a["request"], "risk": "med",
					})
				}
			}
			if list, err := ac.ListElicitations(threadID); err == nil {
				for _, e := range list {
					s.PublishEvent(threadID, "elicit/request", map[string]any{
						"elicit_id": e["elicit_id"], "thread_id": threadID,
						"schema": e["schema"], "prompt": e["prompt"],
					})
				}
			}
		}
		return api.AttachResult{Thread: th, LastSeq: th.LastSeq, Replayed: len(items), HasMore: hasMore, CaughtUp: !hasMore}, nil
	case "thread/detach":
		s.mu.Lock()
		delete(s.subs, connID)
		delete(s.sessions, connID)
		s.mu.Unlock()
		return map[string]any{"ok": true}, nil
	case "turn/start":
		text := pstr(p, "message", "text")
		if adv {
			turnID, err := ac.StartTurnFull(pstr(p, "thread_id"), text, attachments(p), pmap(p, "overrides"), pstr(p, "client_req_id"))
			if err != nil {
				return nil, toRPC(err)
			}
			return map[string]any{"turn_id": turnID}, nil
		}
		providerID := pstr(p, "provider_id")
		model := pstr(p, "model")
		if providerID == "" {
			providerID = "fake"
		}
		if model == "" {
			model = "fake-1"
		}
		turnID, err := s.core.StartTurn(pstr(p, "thread_id"), text, providerID, model)
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"turn_id": turnID}, nil
	case "turn/steer":
		if !adv {
			return unsupported()
		}
		if err := ac.SteerTurn(pstr(p, "thread_id"), pstr(p, "message", "text")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "turn/compact":
		if !adv {
			return unsupported()
		}
		item, err := ac.CompactThread(pstr(p, "thread_id"), pstr(p, "focus"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"item": item}, nil
	case "turn/interrupt":
		if !adv {
			return unsupported()
		}
		if err := ac.InterruptTurn(pstr(p, "thread_id", "threadId")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil

	case "approval/respond":
		id := pstr(p, "approval_id")
		decision := pstr(p, "decision")
		device := pstr(p, "device_id")
		ap, _ := s.approvals.Get(id)
		won, status := s.approvals.Respond(id, decision == "allow" || decision == "approved", device, pmap(p, "memo"))
		if won && ap.Kind == "trust" && adv && (status == "approved") {
			projectID, _ := ap.Request["project_id"].(string)
			if projectID == "" {
				projectID = "default"
			}
			_ = ac.ApproveTrust(projectID, device)
		}
		return map[string]any{"ok": true, "winner": won, "status": status}, nil
	case "approval/list":
		if !adv {
			return unsupported()
		}
		list, err := ac.ListApprovals(pstr(p, "thread_id"), pstr(p, "status"), intOrDefault(pint(p, "limit"), 100))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"approvals": list}, nil
	case "approval/get":
		if !adv {
			return unsupported()
		}
		a, err := ac.GetApproval(pstr(p, "approval_id"))
		if err != nil {
			return nil, toRPC(err)
		}
		return a, nil
	case "elicit/respond":
		id := pstr(p, "elicit_id", "requestId", "request_id")
		if adv {
			if err := ac.ResolveElicitation(id, pmap(p, "result", "response")); err != nil {
				return nil, toRPC(err)
			}
			return map[string]any{"ok": true}, nil
		}
		return map[string]any{"ok": s.approvals.ElicitRespond(id, pmap(p, "result", "response"))}, nil
	case "elicit/list":
		if !adv {
			return unsupported()
		}
		list, err := ac.ListElicitations(pstr(p, "thread_id"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"elicitations": list}, nil

	case "config/read":
		if !adv {
			return unsupported()
		}
		cfg, ver, err := ac.ConfigRead(pstr(p, "scope"), pstr(p, "project_id"), pstr(p, "thread_id"), pstrs(p, "keys"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"config": cfg, "version": ver}, nil
	case "config/write":
		if !adv {
			return unsupported()
		}
		ver, err := ac.ConfigWrite(pstr(p, "scope"), pstr(p, "project_id"), pstr(p, "thread_id"), pmap(p, "patch"), pstr(p, "actor_note", "actorNote"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"version": ver}, nil
	case "config/schema":
		if !adv {
			return unsupported()
		}
		return map[string]any{"jsonSchema": ac.ConfigSchema()}, nil
	case "provider/list", "provider/models":
		var list []api.ProviderInfo
		if adv {
			list = ac.ProviderList()
		}
		return map[string]any{"providers": list}, nil
	case "provider/test":
		if !adv {
			return unsupported()
		}
		res, err := ac.ProviderTest(pstr(p, "provider_id", "providerId"), pstr(p, "model"))
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil
	case "provider/setSecret":
		if !adv {
			return unsupported()
		}
		if err := ac.ProviderSetSecret(pstr(p, "name"), pstr(p, "value")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil

	case "mcp/list", "mcp/status":
		var list []map[string]any
		if adv {
			list = ac.MCPList()
		}
		return map[string]any{"servers": list}, nil
	case "mcp/restart":
		if !adv {
			return unsupported()
		}
		if err := ac.MCPRestart(pstr(p, "server")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "mcp/setEnabled":
		if !adv {
			return unsupported()
		}
		if err := ac.MCPSetEnabled(ctx, pstr(p, "server"), pbool(p, "enabled")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "mcp/oauth_start":
		if !adv {
			return unsupported()
		}
		res, err := ac.MCPOAuthStart(pstr(p, "server"))
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil
	case "mcp/oauthCallback":
		if !adv {
			return unsupported()
		}
		res, err := ac.MCPOAuthCallback(pstr(p, "server"), pstr(p, "code"), pstr(p, "state"))
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil
	case "mcp/oauth_refresh":
		if !adv {
			return unsupported()
		}
		res, err := ac.MCPOAuthRefresh(pstr(p, "server"))
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil
	case "mcp/app_call":
		if !adv {
			return unsupported()
		}
		res, err := ac.MCPAppCall(pstr(p, "server"), pstr(p, "call_id", "callId"), pstr(p, "tool"), pstr(p, "args", "args_json", "payload"))
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil
	case "mcp/resource_list":
		var list []map[string]any
		if adv {
			list = ac.MCPResourceList(pstr(p, "server"))
		}
		return map[string]any{"resources": list}, nil
	case "mcp/resource_read":
		if !adv {
			return unsupported()
		}
		text, err := ac.MCPResourceRead(pstr(p, "server"), pstr(p, "uri"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"text": text}, nil
	case "mcp/prompt_list":
		var list []map[string]any
		if adv {
			list = ac.MCPPromptList(pstr(p, "server"))
		}
		return map[string]any{"prompts": list}, nil
	case "mcp/prompt_get":
		if !adv {
			return unsupported()
		}
		text, err := ac.MCPPromptGet(pstr(p, "server"), pstr(p, "name"), pstr(p, "args", "args_json"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"text": text}, nil
	case "skill/list":
		var list []map[string]any
		if adv {
			list = ac.SkillList(pstr(p, "scope"))
		}
		return map[string]any{"skills": list}, nil
	case "skill/read":
		if !adv {
			return unsupported()
		}
		content, err := ac.SkillRead(pstr(p, "name"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"content": content}, nil
	case "hook/list":
		var list []map[string]any
		if adv {
			list = ac.HookList()
		}
		return map[string]any{"hooks": list}, nil
	case "hook/test":
		if !adv {
			return unsupported()
		}
		res, err := ac.HookTest(pstr(p, "event"), pmap(p, "payload"))
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil

	case "memory/list":
		if !adv {
			return unsupported()
		}
		list, err := ac.MemoryList(pstr(p, "scope"), pstr(p, "scope_id"), intOrDefault(pint(p, "limit"), 50))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"memories": list}, nil
	case "memory/search":
		if !adv {
			return unsupported()
		}
		list, err := ac.MemorySearch(pstr(p, "query"), pstr(p, "scope"), pstr(p, "scope_id"), intOrDefault(pint(p, "limit"), 20))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"memories": list}, nil
	case "memory/write":
		if !adv {
			return unsupported()
		}
		id, err := ac.MemoryWrite(pstr(p, "scope"), pstr(p, "scope_id"), pstr(p, "kind"), pstr(p, "content"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"memory_id": id}, nil
	case "memory/update":
		if !adv {
			return unsupported()
		}
		if err := ac.MemoryUpdate(pstr(p, "memory_id", "id"), pmap(p, "patch")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "memory/delete":
		if !adv {
			return unsupported()
		}
		if err := ac.MemoryDelete(pstr(p, "memory_id", "id")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil

	case "fs/list":
		if !adv {
			return unsupported()
		}
		list, err := ac.FSList(pstr(p, "path"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"entries": list}, nil
	case "fs/read":
		if !adv {
			return unsupported()
		}
		content, err := ac.FSRead(pstr(p, "path"), int(pint(p, "offset")), int(pint(p, "limit")))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"content": content}, nil
	case "blob/put":
		if !adv {
			return unsupported()
		}
		data, err := base64.StdEncoding.DecodeString(pstr(p, "bytes_b64", "bytesB64"))
		if err != nil {
			return nil, api.NewError(api.CodeBadParams, "bad bytes_b64", "invalid_config", false)
		}
		res, err := ac.BlobPut(pstr(p, "blob_id", "blobId"), int(pint(p, "chunk_index", "chunkIndex")), data, pbool(p, "eof"), pstr(p, "mime"))
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil
	case "blob/get":
		if !adv {
			return unsupported()
		}
		b, eof, total, err := ac.BlobGet(pstr(p, "sha256"), int(pint(p, "offset")), int(pint(p, "length")))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"bytes_b64": base64.StdEncoding.EncodeToString(b), "eof": eof, "total_size": total}, nil

	case "device/list":
		var list []map[string]any
		if adv {
			list = ac.DeviceList()
		}
		return map[string]any{"devices": list}, nil
	case "device/revoke":
		if !adv {
			return unsupported()
		}
		if err := ac.DeviceRevoke(pstr(p, "device_id")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "device/pair":
		if s.Pair == nil {
			return nil, api.NewError(api.CodeAuth, "pairing unavailable", "auth", false)
		}
		pub, err := base64.RawURLEncoding.DecodeString(pstr(p, "pubkey"))
		if err != nil {
			return nil, api.NewError(api.CodeBadParams, "bad pubkey", "invalid_config", false)
		}
		d, err := s.Pair.Confirm(pstr(p, "code"), pstr(p, "name"), pub, []string{"chat"})
		if err != nil {
			return nil, api.NewError(api.CodeAuth, err.Error(), "auth", false)
		}
		return map[string]any{"device_id": d.ID, "scopes": d.Scopes}, nil
	case "system/info":
		info := map[string]any{
			"bin_ver": s.Version, "protocol_ver": api.Protocol, "min_compatible": api.Protocol,
			"capabilities": map[string]any{"sandbox": s.Sandbox, "features": s.Features},
			"metrics":      s.Metrics(),
		}
		if adv {
			if trusted, fp, err := ac.TrustStatus("default"); err == nil {
				info["trust"] = map[string]any{"trusted": trusted, "fingerprint": fp}
			}
		}
		return info, nil
	case "system/ping":
		return map[string]any{"server_time": s.Now(), "echo": p["id"]}, nil
	case "system/doctor":
		return map[string]any{
			"checks": []map[string]any{
				{"name": "sandbox", "status": "warn", "detail": "capability=" + s.Sandbox},
				{"name": "protocol", "status": "ok", "detail": api.Protocol},
			},
		}, nil
	case "system/usage":
		if !adv {
			return unsupported()
		}
		list, err := ac.Usage(pstr(p, "thread_id"), intOrDefault(pint(p, "limit"), 100))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"usage": list}, nil
	case "system/config":
		return map[string]any{"ok": true}, nil
	case "system/requests":
		if !adv {
			return unsupported()
		}
		return map[string]any{"requests": ac.RequestLog(pstr(p, "thread_id"))}, nil
	case "executor/list":
		return map[string]any{"executors": []map[string]any{{
			"id": "local", "platform": map[string]any{"os": runtime.GOOS, "arch": runtime.GOARCH, "shell": "sh", "sandbox": s.Sandbox, "tools": []string{}},
		}}}, nil
	case "executor/run":
		// Remote execution surface, Plan 14 §5 option A-minimal (frozen):
		// only `executor/run` (+ `executor/list` for platform discovery);
		// files stay on the existing `fs/*`+`blob/*` methods (no dual
		// track). Opt-in via serve --executor-run: without LocalRun the
		// method is closed. Scope matrix already gates executor/* to
		// exec-proxy exclusive (admin implies all).
		if s.LocalRun == nil {
			return nil, api.NewError(api.CodeBadMethod, "executor/run not enabled (serve --executor-run)", "invalid_config", false)
		}
		command := pstr(p, "command")
		if strings.TrimSpace(command) == "" {
			return nil, api.NewError(api.CodeBadParams, "command is required", "invalid_config", false)
		}
		if len(command) > 1024*1024 {
			return nil, api.NewError(api.CodeBadParams, "command too large", "invalid_config", false)
		}
		var env []string
		if arr, ok := p["env"].([]any); ok {
			if len(arr) > 64 {
				return nil, api.NewError(api.CodeBadParams, "env exceeds 64 entries", "invalid_config", false)
			}
			for _, x := range arr {
				s, ok := x.(string)
				if !ok || len(s) > 4096 || !strings.Contains(s, "=") {
					return nil, api.NewError(api.CodeBadParams, "env must be K=V strings", "invalid_config", false)
				}
				env = append(env, s)
			}
		}
		timeout := time.Duration(pint(p, "timeout_ms")) * time.Millisecond
		if timeout <= 0 {
			timeout = 60 * time.Second
		}
		if timeout > 10*time.Minute {
			timeout = 10 * time.Minute
		}
		rctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		stdout, stderr, code, err := s.LocalRun(rctx, command, pstr(p, "cwd"), env, timeout)
		if err != nil {
			// A run that hits the deadline is a completed run with the
			// conventional 124 timeout status, not an RPC failure.
			if rctx.Err() == context.DeadlineExceeded {
				return map[string]any{"stdout": stdout, "stderr": stderr, "exit_code": 124}, nil
			}
			return nil, toRPC(err)
		}
		return map[string]any{"stdout": stdout, "stderr": stderr, "exit_code": code}, nil
	default:
		return nil, api.NewError(api.CodeBadMethod, "unknown method: "+req.Method, "invalid_config", false)
	}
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
