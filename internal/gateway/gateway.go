package gateway

import (
	"context"
	"strings"
	"sync"
	"time"

	"nekomata/api"
)

// Server routes NMP methods to the CoreService.
type Server struct {
	core api.CoreService
	mu   sync.Mutex
	sessions map[string]string
	local bool // loopback bearer: transport identity (Plan 14 S1)
	scopes map[string]Scope // connID -> granted scope
	presence map[string]map[string]int64 // threadID -> connID -> lastSeenMs
	Audit func(rec map[string]any)
	Now func() int64
	approvals *Approvals
}

func New(core api.CoreService) *Server {
	s := &Server{core: core, sessions: map[string]string{}, scopes: map[string]Scope{}, presence: map[string]map[string]int64{}, approvals: NewApprovals(), local: true, Now: nowMs}
	s.approvals.OnPersist = func(a Approval) { _ = core.CreateApproval(a.ID, a.ThreadID, a.Tool, a.Kind, a.Request) }
	s.approvals.OnResolve = func(a Approval) { _, _ = core.CASApproval(a.ID, "pending", a.Status, a.Response) }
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
	if sc, ok := s.scopes[connID]; ok { return sc }
	if s.local { return ScopeAdmin }
	return ScopeNone
}

func (s *Server) audit(rec map[string]any) {
	if s.Audit != nil { s.Audit(rec) }
}

func (s *Server) Dispatch(ctx context.Context, connID string, req api.Request) (any, *api.RPCError) {
	start := time.Now()
	if !authorize(s.connScope(connID), req.Method) {
	s.audit(map[string]any{"method": req.Method, "conn": connID, "ok": false, "error": "scope", "latency_ms": time.Since(start).Milliseconds()})
		return nil, api.NewError(api.CodeScope, "scope denied: "+req.Method, "scope", false)
	}
	res, rpcErr := s.dispatchInner(ctx, connID, req)
	ok := rpcErr == nil
	s.audit(map[string]any{"method": req.Method, "conn": connID, "ok": ok, "latency_ms": time.Since(start).Milliseconds()})
	return res, rpcErr
}

func (s *Server) dispatchInner(ctx context.Context, connID string, req api.Request) (any, *api.RPCError) {
	params := req.Params
	if params == nil {
		params = map[string]any{}
	}
	switch req.Method {
	case "initialize":
		return api.InitializeResult{
			Protocol: api.Protocol,
			Server: api.ServerInfo{Version: "0.1.0-m0", Platform: "go"},
			Capabilities: api.SrvCaps{Sandbox: "none", Executors: []string{"local"}, Features: []string{"memory"}},
			Limits: api.DefaultLimits(),
		}, nil
	case "thread/create":
		projectID, _ := params["project_id"].(string)
		title, _ := params["title"].(string)
		if title == "" {
			title = "untitled"
		}
		th, err := s.core.CreateThread(projectID, title)
		if err != nil {
			return nil, toRPC(err)
		}
		return th, nil
	case "thread/list":
		projectID, _ := params["project_id"].(string)
		ths, err := s.core.ListThreads(projectID)
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"threads": ths}, nil
	case "thread/read":
		threadID, _ := params["thread_id"].(string)
		var afterSeq int64
		if v, ok := params["after_seq"].(float64); ok {
			afterSeq = int64(v)
		}
		limit := 200
		if v, ok := params["limit"].(float64); ok && v > 0 && v <= 2000 { limit = int(v) }
		th, items, err := s.core.ReadThread(threadID, afterSeq, limit)
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"thread": th, "items": items}, nil
	case "thread/attach":
		threadID, _ := params["thread_id"].(string)
		var afterSeq int64
		if v, ok := params["after_seq"].(float64); ok {
			afterSeq = int64(v)
		}
		limit := 100
		if v, ok := params[`limit`].(float64); ok && v > 0 && v <= 2000 { limit = int(v) }
		th, items, err := s.core.ReadThread(threadID, afterSeq, limit+1)
		if err != nil {
			return nil, toRPC(err)
		}
		hasMore := len(items) > limit
		if hasMore { items = items[:limit] }
		s.mu.Lock()
		s.sessions[connID] = threadID
		if s.presence[threadID] == nil { s.presence[threadID] = map[string]int64{} }
		s.presence[threadID][connID] = nowMs()
		s.mu.Unlock()
		return api.AttachResult{Thread: th, LastSeq: th.LastSeq, Replayed: len(items), HasMore: hasMore, CaughtUp: !hasMore}, nil
	case "turn/start":
		threadID, _ := params["thread_id"].(string)
		text, _ := params["text"].(string)
		providerID, _ := params["provider_id"].(string)
		model, _ := params["model"].(string)
		if providerID == "" {
			providerID = "fake"
		}
		if model == "" {
			model = "fake-1"
		}
		turnID, err := s.core.StartTurn(threadID, text, providerID, model)
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"turn_id": turnID}, nil
	case "approval/respond":
		id, _ := params["approval_id"].(string)
		decision, _ := params["decision"].(string)
		device, _ := params["device_id"].(string)
		won, status := s.approvals.Respond(id, decision == "approved", device, params)
		return map[string]any{"winner": won, "status": status}, nil
	case "elicit/request":
		threadID, _ := params["thread_id"].(string)
		prompt, _ := params["prompt"].(string)
		id := s.approvals.ElicitRequest(threadID, nil, prompt)
		return map[string]any{"elicit_id": id}, nil
	case "elicit/respond":
		id, _ := params["elicit_id"].(string)
		resp, _ := params["response"].(map[string]any)
		ok := s.approvals.ElicitRespond(id, resp)
		return map[string]any{"ok": ok}, nil
	case "system/info":
		return map[string]any{"bin_ver": "0.1.0-m0", "protocol_ver": api.Protocol, "min_compatible": api.Protocol}, nil
	default:
		return nil, api.NewError(api.CodeBadMethod, "unknown method: "+req.Method, "invalid_config", false)
	}
}

func toRPC(err error) *api.RPCError {
	msg := err.Error()
	switch {
	case strings.HasPrefix(msg, "not_found"):
		return api.NewError(api.CodeNotFound, msg, "not_found", false)
	case strings.HasPrefix(msg, "conflict"):
		return api.NewError(api.CodeConflict, msg, "conflict", false)
	case strings.HasPrefix(msg, "auth"):
		return api.NewError(api.CodeAuth, msg, "auth", false)
	case strings.HasPrefix(msg, "scope"):
		return api.NewError(api.CodeScope, msg, "scope", false)
	case strings.HasPrefix(msg, "invalid_config"):
		return api.NewError(api.CodeInvalidConfig, msg, "invalid_config", false)
	case strings.HasPrefix(msg, "provider"):
		return api.NewError(api.CodeProvider, msg, "provider", true)
	default:
		return api.NewError(api.CodeInternal, msg, "internal", true)
	}
}
