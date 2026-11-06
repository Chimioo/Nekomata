package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"nekomata/api"
	"nekomata/internal/config"
	"nekomata/internal/domain"
	"nekomata/internal/errx"
	"nekomata/internal/exec"
	"nekomata/internal/hook"
	"nekomata/internal/mcp"
	"nekomata/internal/memory"
	"nekomata/internal/skill"
	"nekomata/internal/store"
)

// Service adapts Runtime + supporting services to api.CoreService and
// api.AdvancedCore (keeps gateway decoupled from agent internals).
type Service struct {
	R                  *Runtime
	Cfg                *config.Service
	Secrets            *config.SecretStore
	Memory             *memory.Service
	MCP                *mcp.Manager
	Skills             []skill.Skill
	Hooks              *hook.Engine
	HooksCfg           []hook.Hook
	Workspace          exec.WorkspaceSession
	BlobDir            string
	ProjectID          string
	// OAuthDoer issues IdP HTTP calls for the MCP device/code flows
	// (Plan 09 §6); nil uses http.DefaultClient.
	OAuthDoer          mcp.HTTPDoer
	ProjectRoot        string
	Fingerprint        string
	Trusted            bool
	ConfiguredPermMode string

	mu      sync.Mutex
	sinks   map[string]func(threadID, method string, params map[string]any)
	reqIDs  map[string]reqIDRec
	uploads map[string]*blobUpload
}

type reqIDRec struct {
	turnID string
	at     int64
}

type blobUpload struct {
	mime  string
	parts map[int][]byte
}

var _ api.AdvancedCore = (*Service)(nil)

// NewService wires events and returns a ready Service.
func NewService(rt *Runtime) *Service {
	s := &Service{R: rt}
	s.wire()
	return s
}

func (s *Service) wire() {
	if s.R == nil {
		return
	}
	s.R.EventSink = s.Broadcast
	if s.Cfg != nil {
		_ = s.Cfg
	}
}

func (s *Service) sinkMap() map[string]func(threadID, method string, params map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sinks == nil {
		s.sinks = map[string]func(threadID, method string, params map[string]any){}
	}
	return s.sinks
}

// TrustStatus reports whether the project fingerprint is confirmed.
func (s *Service) TrustStatus(projectID string) (bool, string, error) {
	if s.Trusted {
		return true, s.Fingerprint, nil
	}
	rec, err := s.R.st.GetTrust(context.Background(), projectID)
	if err != nil {
		return false, s.Fingerprint, nil
	}
	return rec.Fingerprint == s.Fingerprint && s.Fingerprint != "", s.Fingerprint, nil
}

// ApproveTrust records the current fingerprint after an admin confirmation.
func (s *Service) ApproveTrust(projectID, deviceID string) error {
	if err := s.R.st.SetTrust(context.Background(), store.TrustRec{
		ProjectID: projectID, Fingerprint: s.Fingerprint, DecidedBy: deviceID,
	}); err != nil {
		return err
	}
	s.Trusted = true
	if s.ConfiguredPermMode != "" && s.R.PermMode == "readonly" {
		s.R.PermMode = s.ConfiguredPermMode
	}
	return nil
}

func (s *Service) Subscribe(connID string, fn func(threadID, method string, params map[string]any)) {
	s.sinkMap()[connID] = fn
}

func (s *Service) Unsubscribe(connID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sinks, connID)
}

// Broadcast fans an agent event out to every subscribed gateway connection.
func (s *Service) Broadcast(threadID, method string, params map[string]any) {
	s.mu.Lock()
	sinks := make([]func(string, string, map[string]any), 0, len(s.sinks))
	for _, fn := range s.sinks {
		sinks = append(sinks, fn)
	}
	s.mu.Unlock()
	for _, fn := range sinks {
		fn(threadID, method, params)
	}
}

func (s *Service) CreateThread(projectID, title string) (api.Thread, error) {
	if projectID == "" {
		return api.Thread{}, errx.InvalidConfig("project_id required")
	}
	if title == "" {
		title = "untitled"
	}
	now := time.Now().UTC().UnixMilli()
	t := domain.Thread{
		ID: string(domain.NewID()), ProjectID: projectID, Title: title,
		Profile: domain.Profile{}, MemoryMode: "inherit", CreatedAt: now, UpdatedAt: now,
	}
	if err := s.R.st.CreateThread(context.Background(), t); err != nil {
		return api.Thread{}, err
	}
	return toAPIThread(t), nil
}

func (s *Service) ListThreads(projectID string) ([]api.Thread, error) {
	ths, _, err := s.R.st.ListThreads(context.Background(), projectID, 100, "")
	if err != nil {
		return nil, err
	}
	out := make([]api.Thread, 0, len(ths))
	for _, t := range ths {
		out = append(out, toAPIThread(t))
	}
	return out, nil
}

func (s *Service) ListThreadsPaged(projectID string, limit int, cursor string, archived bool) ([]api.Thread, string, error) {
	ths, next, err := s.R.st.ListThreads(context.Background(), projectID, limit, cursor)
	if err != nil {
		return nil, "", err
	}
	out := make([]api.Thread, 0, len(ths))
	for _, t := range ths {
		if archived && t.Archived == 0 {
			continue
		}
		if !archived && t.Archived != 0 {
			continue
		}
		out = append(out, toAPIThread(t))
	}
	return out, next, nil
}

func (s *Service) ReadThread(threadID string, afterSeq int64, limit int) (api.Thread, []api.Item, error) {
	th, err := s.R.st.GetThread(context.Background(), threadID)
	if err != nil {
		return api.Thread{}, nil, err
	}
	items, err := s.R.st.ListItems(context.Background(), threadID, afterSeq, limit)
	if err != nil {
		return api.Thread{}, nil, err
	}
	out := make([]api.Item, 0, len(items))
	for _, it := range items {
		out = append(out, toAPIItem(it))
	}
	return toAPIThread(th), out, nil
}

func (s *Service) StartTurn(threadID, text, providerID, model string) (string, error) {
	return s.R.StartTurn(context.Background(), threadID, text, StartOpts{ProviderID: providerID, Model: model})
}

func (s *Service) StartTurnFull(threadID, text string, attachments []map[string]any, overrides map[string]any, clientReqID string) (string, error) {
	if clientReqID != "" {
		s.mu.Lock()
		if s.reqIDs == nil {
			s.reqIDs = map[string]reqIDRec{}
		}
		key := threadID + "\x00" + clientReqID
		if rec, ok := s.reqIDs[key]; ok && time.Now().UnixMilli()-rec.at < 24*3600*1000 {
			s.mu.Unlock()
			return rec.turnID, nil
		}
		s.mu.Unlock()
	}
	providerID, model := "", ""
	if s.Cfg != nil {
		cfg := s.Cfg.Read()
		if ref, ok := cfg.Profiles["default"]; ok {
			providerID, model = ref.Provider, ref.Model
		}
	}
	if providerID == "" && s.R != nil && s.R.hub != nil {
		if list := s.R.hub.List(); len(list) > 0 {
			providerID = list[0].ID
			if len(list[0].Models) > 0 {
				model = list[0].Models[0]
			}
		}
	}
	turnID := string(domain.NewID())
	if clientReqID != "" {
		s.mu.Lock()
		s.reqIDs[threadID+"\x00"+clientReqID] = reqIDRec{turnID: turnID, at: time.Now().UnixMilli()}
		s.mu.Unlock()
	}
	// NMP turn/start returns immediately; the actor streams delta events.
	go func() {
		_, _ = s.R.StartTurn(context.Background(), threadID, text, StartOpts{
			ProviderID: providerID, Model: model, Attachments: attachments,
			Overrides: overrides, ClientReqID: clientReqID, TurnID: turnID,
		})
	}()
	return turnID, nil
}

func (s *Service) SteerTurn(threadID, message string) error {
	return s.R.Steer(context.Background(), threadID, message)
}

func (s *Service) InterruptTurn(threadID string) error {
	return s.R.Interrupt(context.Background(), threadID)
}

// CompactThread forces an L2 compaction with operator focus (manual
// /compact; Plan 05 §5.5 + /compact). The compaction item is broadcast so
// attached UIs can collapse history without waiting for the next read.
func (s *Service) CompactThread(threadID, focus string) (api.Item, error) {
	it, err := s.R.CompactNow(threadID, focus)
	if err != nil {
		return api.Item{}, err
	}
	saved := toAPIItem(it)
	s.Broadcast(threadID, "item/completed", map[string]any{"thread": threadID, "item": saved})
	return saved, nil
}

func (s *Service) UpdateThreadTitle(threadID, title string) error {
	return s.R.st.UpdateThread(context.Background(), threadID, func(t *domain.Thread) error {
		t.Title = title
		return nil
	})
}

func (s *Service) ArchiveThread(threadID string, archived int) error {
	return s.R.st.UpdateThread(context.Background(), threadID, func(t *domain.Thread) error {
		if archived < 0 || archived > 2 {
			return errx.InvalidConfig("archived must be 0..2")
		}
		t.Archived = archived
		return nil
	})
}

func (s *Service) ForkThread(threadID string, atSeq int64, title string) (api.Thread, error) {
	ctx := context.Background()
	src, err := s.R.st.GetThread(ctx, threadID)
	if err != nil {
		return api.Thread{}, err
	}
	items, err := s.R.st.ListItems(ctx, threadID, 0, 4000)
	if err != nil {
		return api.Thread{}, err
	}
	now := time.Now().UTC().UnixMilli()
	if title == "" {
		title = src.Title + " (fork)"
	}
	nt := domain.Thread{
		ID: string(domain.NewID()), ProjectID: src.ProjectID, Title: title,
		ParentThreadID: &src.ID, ForkAtSeq: &atSeq, Profile: src.Profile,
		Overrides: src.Overrides, MemoryMode: src.MemoryMode, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.R.st.CreateThread(ctx, nt); err != nil {
		return api.Thread{}, err
	}
	var copies []domain.Item
	maxSeq := atSeq
	for _, it := range items {
		if it.Seq > atSeq {
			break
		}
		cp := it
		cp.ID = string(domain.NewID())
		cp.ThreadID = nt.ID
		cp.TurnID = nil
		cp.Seq = 0
		cp.SupersededBy = nil
		cp.Payload = deepCopyMap(it.Payload)
		cp.ProviderData = deepCopyMap(it.ProviderData)
		copies = append(copies, cp)
		if it.Seq > maxSeq {
			maxSeq = it.Seq
		}
	}
	if len(copies) > 0 {
		if _, err := s.R.st.AppendItems(ctx, copies); err != nil {
			return api.Thread{}, err
		}
	}
	marker := domain.Item{
		ID: string(domain.NewID()), ThreadID: nt.ID,
		Kind: domain.KindBranchMarker, Origin: domain.OriginSystem, ModelRole: domain.RoleNone,
		Vis: int(domain.VisUI), Status: "completed",
		Payload:   map[string]any{"fromThread": src.ID, "atSeq": atSeq},
		CreatedAt: now,
	}
	_, _ = s.R.st.AppendItem(ctx, marker)
	th, err := s.R.st.GetThread(ctx, nt.ID)
	if err != nil {
		return api.Thread{}, err
	}
	return toAPIThread(th), nil
}

func (s *Service) SearchThreads(query string, projectID *string, limit int) ([]api.SearchHit, error) {
	hits, err := s.R.st.SearchItems(context.Background(), query, projectID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]api.SearchHit, 0, len(hits))
	for _, h := range hits {
		out = append(out, api.SearchHit{ThreadID: h.ThreadID, Seq: h.Seq, Kind: h.Kind, Text: h.Text})
	}
	return out, nil
}

func (s *Service) CreateApproval(id, threadID, tool, kind string, req map[string]any) error {
	return s.R.st.CreateApproval(context.Background(), id, threadID, tool, kind, req)
}

func (s *Service) CASApproval(id, fromStatus, toStatus string, resp map[string]any) (bool, error) {
	return s.R.st.CASApproval(context.Background(), id, fromStatus, toStatus, resp)
}

func (s *Service) GetApproval(id string) (map[string]any, error) {
	a, err := s.R.st.GetApproval(context.Background(), id)
	if err != nil {
		return nil, err
	}
	return approvalMap(a), nil
}

func (s *Service) ListApprovals(threadID, status string, limit int) ([]map[string]any, error) {
	list, err := s.R.st.ListApprovals(context.Background(), threadID, status, limit)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list))
	for _, a := range list {
		out = append(out, approvalMap(a))
	}
	return out, nil
}

func approvalMap(a store.ApprovalRow) map[string]any {
	return map[string]any{
		"approval_id": a.ID, "thread_id": a.ThreadID, "tool": a.Tool, "kind": a.Kind,
		"status": a.Status, "request": a.Request, "response": a.Response,
		"created_at": a.CreatedAt, "resolved_at": a.ResolvedAt, "winner_device": a.Winner,
	}
}

func (s *Service) CreateElicitation(threadID string, schema map[string]any, prompt string) (string, error) {
	id := string(domain.NewID())
	err := s.R.st.CreateElicitation(context.Background(), store.Elicitation{ID: id, ThreadID: threadID, Schema: schema, Prompt: prompt})
	return id, err
}

func (s *Service) CreateElicitationWithID(id, threadID string, schema map[string]any, prompt string) error {
	return s.R.st.CreateElicitation(context.Background(), store.Elicitation{
		ID: id, ThreadID: threadID, Schema: schema, Prompt: prompt,
	})
}

func (s *Service) ResolveElicitation(id string, result map[string]any) error {
	return s.R.st.ResolveElicitation(context.Background(), id, result)
}

func (s *Service) ListElicitations(threadID string) ([]map[string]any, error) {
	list, err := s.R.st.ListPendingElicitations(context.Background(), threadID)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list))
	for _, e := range list {
		out = append(out, map[string]any{
			"elicit_id": e.ID, "thread_id": e.ThreadID, "schema": e.Schema,
			"prompt": e.Prompt, "status": e.Status, "created_at": e.CreatedAt,
		})
	}
	return out, nil
}

func (s *Service) ConfigRead(scope, projectID, threadID string, keys []string) (map[string]any, int64, error) {
	if s.Cfg == nil {
		return nil, 0, errx.InvalidConfig("config service unavailable")
	}
	cfg := s.Cfg.Read()
	if threadID != "" {
		if th, err := s.R.st.GetThread(context.Background(), threadID); err == nil {
			if merged, err := config.ApplyOverrides(cfg, th.Overrides); err == nil {
				cfg = merged
			}
		}
	}
	b, _ := json.Marshal(cfg)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if len(keys) > 0 {
		filtered := map[string]any{}
		for _, k := range keys {
			if v, ok := m[k]; ok {
				filtered[k] = v
			}
		}
		m = filtered
	}
	return m, s.Cfg.Version(), nil
}

func (s *Service) ConfigWrite(scope, projectID, threadID string, patch map[string]any, actorNote string) (int64, error) {
	if s.Cfg == nil {
		return 0, errx.InvalidConfig("config service unavailable")
	}
	switch scope {
	case "thread":
		if threadID == "" {
			return 0, errx.InvalidConfig("thread_id required")
		}
		err := s.R.st.UpdateThread(context.Background(), threadID, func(t *domain.Thread) error {
			if t.Overrides == nil {
				t.Overrides = map[string]any{}
			}
			t.Overrides = mergeAnyMaps(t.Overrides, patch)
			return nil
		})
		return s.Cfg.Version(), err
	case "global", "project":
		path := s.Cfg.GlobalPath()
		if scope == "project" {
			path = s.Cfg.ProjectPath()
			if path == "" {
				return 0, errx.InvalidConfig("project config path unavailable")
			}
		}
		if err := config.WritePatch(path, patch); err != nil {
			return 0, err
		}
		if err := s.Cfg.Reload(); err != nil {
			return 0, err
		}
		return s.Cfg.Version(), nil
	default:
		return 0, errx.InvalidConfig("scope must be global|project|thread")
	}
}

func (s *Service) ConfigSchema() map[string]any { return config.Schema() }

func (s *Service) ProviderList() []api.ProviderInfo {
	var out []api.ProviderInfo
	if s.R == nil || s.R.hub == nil {
		return out
	}
	for _, in := range s.R.hub.List() {
		out = append(out, api.ProviderInfo{ID: in.ID, Models: in.Models})
	}
	return out
}

func (s *Service) ProviderTest(providerID, model string) (map[string]any, error) {
	if s.R == nil || s.R.hub == nil {
		return nil, errx.New(errx.KindProvider, "no provider hub")
	}
	p, err := s.R.hub.Get(providerID, model)
	if err != nil {
		return nil, errx.New(errx.KindProvider, err.Error())
	}
	return map[string]any{"ok": true, "family": p.Family(), "latency_ms": 0}, nil
}

func (s *Service) ProviderSetSecret(name, value string) error {
	if s.Secrets == nil {
		return errx.InvalidConfig("secret store unavailable")
	}
	if s.Secrets.Mem == nil {
		s.Secrets.Mem = map[string]string{}
	}
	s.Secrets.Mem[name] = value
	return nil
}

func (s *Service) MCPList() []map[string]any {
	if s.MCP == nil {
		return nil
	}
	return s.MCP.Servers()
}

func (s *Service) MCPRestart(server string) error {
	if s.MCP == nil {
		return errx.InvalidConfig("mcp manager unavailable")
	}
	if err := s.MCP.Restart(server); err != nil {
		return errx.NotFound(err.Error())
	}
	return nil
}

func (s *Service) MCPSetEnabled(ctx context.Context, server string, enabled bool) error {
	if s.MCP == nil {
		return errx.InvalidConfig("mcp manager unavailable")
	}
	if err := s.MCP.SetEnabled(ctx, server, enabled); err != nil {
		if strings.Contains(err.Error(), "not found") {
			return errx.NotFound(err.Error())
		}
		return err
	}
	return nil
}

// MCPResourceList reports the merged resource directory (Plan 09 §4 NMP
// surface); empty server lists every server. Nil-safe like MCPList.
func (s *Service) MCPResourceList(server string) []map[string]any {
	if s.MCP == nil {
		return nil
	}
	out := []map[string]any{}
	for _, r := range s.MCP.Resources() {
		if server != "" && r.Server != server {
			continue
		}
		out = append(out, map[string]any{
			"server": r.Server, "uri": r.URI, "name": r.Name,
			"description": r.Description, "mime": r.MIME,
		})
	}
	return out
}

// MCPAppCall routes one sandbox page tool call into the owning server and
// reports the escaped result (Plan 09 §5). The wire name is resolved with
// the same frozen rule as model tools.
func (s *Service) MCPAppCall(server, callID, tool, args string) (map[string]any, error) {
	if s.MCP == nil {
		return nil, errx.InvalidConfig("mcp manager unavailable")
	}
	if server == "" || tool == "" {
		return nil, errx.InvalidConfig("server and tool are required")
	}
	text, err := s.MCP.Call(context.Background(), mcp.WireName(server, tool), args)
	if err != nil {
		return nil, err
	}
	return map[string]any{"call_id": callID, "server": server, "tool": tool, "result": text}, nil
}

// MCPResourceRead fetches one resource body (already fragment-escaped by the
// manager, Plan 09 §7) and fans out mcp/app for ui:// HTML documents.
func (s *Service) MCPResourceRead(server, uri string) (string, error) {
	if s.MCP == nil {
		return "", errx.InvalidConfig("mcp manager unavailable")
	}
	if server == "" || uri == "" {
		return "", errx.InvalidConfig("server and uri are required")
	}
	text, err := s.MCP.ReadResource(context.Background(), server, uri)
	if err != nil {
		return "", err
	}
	for _, r := range s.MCP.Resources() {
		if r.Server == server && r.URI == uri && mcp.IsAppResource(uri, r.MIME) {
			sum := sha256.Sum256([]byte(text))
			s.Broadcast("", "mcp/app", map[string]any{
				"server": server, "uri": uri, "mime": r.MIME,
				"sha256": hex.EncodeToString(sum[:]), "size": len(text),
				"csp": mcp.DefaultAppCSP,
			})
			break
		}
	}
	return text, nil
}

// MCPPromptList reports the merged prompt directory (/mcp.server.prompt).
func (s *Service) MCPPromptList(server string) []map[string]any {
	if s.MCP == nil {
		return nil
	}
	out := []map[string]any{}
	for _, p := range s.MCP.Prompts() {
		if server != "" && p.Server != server {
			continue
		}
		args := make([]map[string]any, 0, len(p.Args))
		for _, a := range p.Args {
			args = append(args, map[string]any{
				"name": a.Name, "description": a.Description, "required": a.Required,
			})
		}
		out = append(out, map[string]any{
			"server": p.Server, "name": p.Name,
			"description": p.Description, "args": args,
		})
	}
	return out
}

// MCPPromptGet renders one prompt template via the owning server.
func (s *Service) MCPPromptGet(server, name, args string) (string, error) {
	if s.MCP == nil {
		return "", errx.InvalidConfig("mcp manager unavailable")
	}
	if server == "" || name == "" {
		return "", errx.InvalidConfig("server and name are required")
	}
	return s.MCP.GetPrompt(context.Background(), server, name, args)
}

// MCPOAuthStart begins the device-code flow for an oauth server (Plan 09 §6):
// the returned auth_url/fallback_code travel to the UI via the mcp/oauth
// event, and the user completes authorization on any device.
func (s *Service) MCPOAuthStart(server string) (map[string]any, error) {
	if s.MCP == nil {
		return nil, errx.InvalidConfig("mcp manager unavailable")
	}
	cfg, err := s.oauthConfig(server)
	if err != nil {
		return nil, err
	}
	dc, err := mcp.StartDeviceFlow(context.Background(), s.OAuthDoer, cfg)
	if err != nil {
		s.MCP.SetStatus(server, "failed")
		return nil, err
	}
	now := time.Now().UTC().UnixMilli()
	s.MCP.SetOAuthPending(&mcp.OAuthPending{
		Server: server, DC: dc,
		ExpiresAtMs: now + dc.ExpiresInSec*1000,
		IntervalSec: dc.IntervalSec,
	})
	s.MCP.SetStatus(server, "auth_required")
	out := map[string]any{
		"server": server, "auth_url": dc.VerificationCompleteURI,
		"fallback_code": dc.UserCode, "expires_in": dc.ExpiresInSec,
	}
	s.Broadcast("", "mcp/oauth", out)
	return out, nil
}

// MCPOAuthCallback serves mcp/oauthCallback in two modes: with a code it
// performs the authorization-code exchange; without one it performs a single
// rate-limited device poll (the UI polls until authorized).
func (s *Service) MCPOAuthCallback(server, code, _ string) (map[string]any, error) {
	if s.MCP == nil {
		return nil, errx.InvalidConfig("mcp manager unavailable")
	}
	cfg, err := s.oauthConfig(server)
	if err != nil {
		return nil, err
	}
	if code != "" {
		tok, err := mcp.ExchangeCode(context.Background(), s.OAuthDoer, cfg, code, "")
		if err != nil {
			return nil, err
		}
		return s.finishOAuth(server, tok), nil
	}
	pend, ok := s.MCP.OAuthPending(server)
	if !ok {
		return nil, errx.NotFound("no pending authorization for " + server)
	}
	now := time.Now().UTC().UnixMilli()
	if now > pend.ExpiresAtMs {
		s.MCP.ClearOAuthPending(server)
		s.MCP.SetStatus(server, "failed")
		return nil, errx.InvalidConfig("device code expired; restart with mcp/oauth_start")
	}
	if now-pend.LastPollMs < pend.IntervalSec*1000 {
		return map[string]any{
			"server": server, "status": "pending",
			"retry_after_ms": pend.IntervalSec*1000 - (now - pend.LastPollMs),
		}, nil
	}
	tok, outcome, err := mcp.PollDeviceToken(context.Background(), s.OAuthDoer, cfg, pend.DC.DeviceCode)
	switch outcome {
	case mcp.PollSlowDown:
		s.MCP.TouchOAuthPoll(server, 5, now)
		return map[string]any{"server": server, "status": "slow_down"}, nil
	case mcp.PollPending:
		s.MCP.TouchOAuthPoll(server, 0, now)
		return map[string]any{"server": server, "status": "pending"}, nil
	case mcp.PollAuthorized:
		return s.finishOAuth(server, tok), nil
	default:
		s.MCP.ClearOAuthPending(server)
		s.MCP.SetStatus(server, "failed")
		if err == nil {
			err = errx.InvalidConfig("authorization failed")
		}
		return nil, err
	}
}

// finishOAuth persists the token triple, wires the live header + expiry
// tracking, clears the pending flow and announces readiness.
func (s *Service) finishOAuth(server string, tok mcp.Token) map[string]any {
	if s.Secrets != nil {
		if s.Secrets.Mem == nil {
			s.Secrets.Mem = map[string]string{}
		}
		s.Secrets.Mem["mcp:"+server] = tok.AccessToken
		if tok.RefreshToken != "" {
			s.Secrets.Mem["mcp:"+server+":refresh"] = tok.RefreshToken
		}
		nowMs := time.Now().UTC().UnixMilli()
		if tok.ExpiresInSec > 0 {
			s.Secrets.Mem["mcp:"+server+":expires_at_ms"] = strconv.FormatInt(nowMs+tok.ExpiresInSec*1000, 10)
		} else {
			delete(s.Secrets.Mem, "mcp:"+server+":expires_at_ms")
		}
	}
	scheme := tok.TokenType
	if scheme == "" {
		scheme = "Bearer"
	}
	_ = s.MCP.SetAuthHeader(server, scheme+" "+tok.AccessToken)
	if tok.ExpiresInSec > 0 {
		s.MCP.NoteTokenExpiry(server, time.Now().UTC().UnixMilli()+tok.ExpiresInSec*1000)
	} else {
		s.MCP.NoteTokenExpiry(server, 0)
	}
	s.MCP.ClearOAuthPending(server)
	s.MCP.SetStatus(server, "ready")
	out := map[string]any{"server": server, "status": "complete"}
	s.Broadcast("", "mcp/oauth", out)
	return out
}

// dropStoredGrant forgets a dead grant (revoked refresh invalidates the
// whole chain, RFC 6749 §5.2 invalid_grant is terminal).
func (s *Service) dropStoredGrant(server string) {
	if s.Secrets == nil {
		return
	}
	delete(s.Secrets.Mem, "mcp:"+server)
	delete(s.Secrets.Mem, "mcp:"+server+":refresh")
	delete(s.Secrets.Mem, "mcp:"+server+":expires_at_ms")
}

// MCPOAuthRefresh rotates the access token via the stored refresh token
// (RFC 6749 §6). A rotated refresh token replaces the stored one; a missing
// stored token is an explicit error, never a silent re-prompt.
func (s *Service) MCPOAuthRefresh(server string) (map[string]any, error) {
	if s.MCP == nil {
		return nil, errx.InvalidConfig("mcp manager unavailable")
	}
	cfg, err := s.oauthConfig(server)
	if err != nil {
		return nil, err
	}
	if s.Secrets == nil {
		return nil, errx.InvalidConfig("no stored refresh token for " + server)
	}
	refresh, ok := s.Secrets.Mem["mcp:"+server+":refresh"]
	if !ok || refresh == "" {
		return nil, errx.InvalidConfig("no stored refresh token for " + server)
	}
	tok, err := mcp.RefreshToken(context.Background(), s.OAuthDoer, cfg, refresh)
	if err != nil {
		if strings.Contains(err.Error(), "invalid_grant") {
			s.dropStoredGrant(server)
		}
		return nil, err
	}
	return s.finishOAuth(server, tok), nil
}

func (s *Service) oauthConfig(server string) (mcp.OAuthConfig, error) {
	if server == "" {
		return mcp.OAuthConfig{}, errx.InvalidConfig("server is required")
	}
	srv, ok := s.MCP.GetServer(server)
	if !ok {
		return mcp.OAuthConfig{}, errx.NotFound("mcp server not found: " + server)
	}
	if srv.Auth != "" && srv.Auth != "oauth" {
		return mcp.OAuthConfig{}, errx.InvalidConfig("mcp server is not oauth: " + server)
	}
	return mcp.OAuthConfig{
		ClientID: srv.OAuth.ClientID, Scopes: srv.OAuth.Scopes,
		DeviceAuthURL: srv.OAuth.DeviceAuthURL, TokenURL: srv.OAuth.TokenURL,
		AuthURL: srv.OAuth.AuthURL,
	}, nil
}

// RefreshSkills swaps the catalog snapshot (hot reload at Turn boundaries).
func (s *Service) RefreshSkills(list []skill.Skill) {
	s.mu.Lock()
	s.Skills = list
	s.mu.Unlock()
}

func (s *Service) SkillList(scope string) []map[string]any {
	s.mu.Lock()
	skills := append([]skill.Skill(nil), s.Skills...)
	s.mu.Unlock()
	out := make([]map[string]any, 0, len(skills))
	for _, sk := range skills {
		if scope != "" && sk.Scope != scope {
			continue
		}
		out = append(out, map[string]any{
			"name": sk.Name, "scope": sk.Scope, "path": sk.Path,
			"description": sk.Description, "enabled": true, "broken": sk.Broken,
			"warnings": sk.Warnings,
		})
	}
	return out
}

func (s *Service) SkillRead(name string) (string, error) {
	s.mu.Lock()
	skills := append([]skill.Skill(nil), s.Skills...)
	s.mu.Unlock()
	for _, sk := range skills {
		if sk.Name == name {
			b, err := os.ReadFile(filepath.Join(sk.Path, "SKILL.md"))
			if err != nil {
				return "", err
			}
			if len(b) > 64*1024 {
				b = b[:64*1024]
			}
			return string(b), nil
		}
	}
	return "", errx.NotFound("skill not found: " + name)
}

func (s *Service) HookList() []map[string]any {
	out := make([]map[string]any, 0, len(s.HooksCfg))
	for _, h := range s.HooksCfg {
		out = append(out, map[string]any{
			"name": h.Name, "event": h.Event, "type": h.Type, "command": h.Command,
			"url": h.URL, "builtin": h.Builtin, "timeout": h.Timeout,
			"on_error": h.OnError, "enabled": h.Enabled, "scope": h.Scope,
			"matcher": map[string]any{"tool": h.Matcher.Tool, "path": h.Matcher.Path, "mcp_server": h.Matcher.MCPServer},
		})
	}
	return out
}

func (s *Service) HookTest(event string, payload map[string]any) (map[string]any, error) {
	if s.Hooks == nil {
		return nil, errx.InvalidConfig("hook engine unavailable")
	}
	reps, updated, dec := s.Hooks.Run(context.Background(), event, payload)
	rs := make([]map[string]any, 0, len(reps))
	for _, r := range reps {
		rs = append(rs, map[string]any{
			"hook": r.Hook, "event": r.Event, "exit_code": r.ExitCode,
			"latency_ms": r.LatencyMs, "decision": r.Decision.Decision,
		})
	}
	return map[string]any{
		"decision": dec.Decision, "reason": dec.Reason,
		"additional_context": dec.AdditionalContext, "updated_input": updated,
		"runs": rs,
	}, nil
}

func (s *Service) MemoryList(scope, scopeID string, limit int) ([]map[string]any, error) {
	if s.Memory == nil {
		return nil, errx.InvalidConfig("memory unavailable")
	}
	list, err := s.Memory.List(context.Background(), memory.Scope(scope), scopeID, limit)
	if err != nil {
		return nil, err
	}
	return memoryMaps(list), nil
}

func (s *Service) MemorySearch(query, scope, scopeID string, limit int) ([]map[string]any, error) {
	if s.Memory == nil {
		return nil, errx.InvalidConfig("memory unavailable")
	}
	list, err := s.Memory.SearchContext(context.Background(), memory.Scope(scope), scopeID, query, limit)
	if err != nil {
		return nil, err
	}
	return memoryMaps(list), nil
}

func (s *Service) MemoryWrite(scope, scopeID, kind, content string) (string, error) {
	if s.Memory == nil {
		return "", errx.InvalidConfig("memory unavailable")
	}
	e, err := s.Memory.WriteContext(context.Background(), memory.Scope(scope), scopeID, kind, content)
	if err != nil {
		return "", err
	}
	return e.ID, nil
}

func (s *Service) MemoryUpdate(id string, patch map[string]any) error {
	if s.Memory == nil {
		return errx.InvalidConfig("memory unavailable")
	}
	return s.Memory.Update(context.Background(), id, func(e *memory.Entry) {
		if v, ok := patch["content"].(string); ok {
			e.Content = v
		}
		if v, ok := patch["kind"].(string); ok {
			e.Kind = v
		}
		if v, ok := patch["status"].(string); ok {
			e.Status = v
		}
		if v, ok := patch["pinned"].(bool); ok {
			e.Pinned = v
		}
		if v, ok := patch["scope"].(string); ok {
			e.Scope = memory.Scope(v)
		}
	})
}

func (s *Service) MemoryDelete(id string) error {
	if s.Memory == nil {
		return errx.InvalidConfig("memory unavailable")
	}
	return s.Memory.Delete(context.Background(), id)
}

func (s *Service) FSList(path string) ([]map[string]any, error) {
	real, err := s.Workspace.Resolve(path)
	if err != nil {
		return nil, errx.New(errx.KindScope, err.Error())
	}
	ents, err := os.ReadDir(real)
	if err != nil {
		return nil, err
	}
	sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
	out := make([]map[string]any, 0, len(ents))
	for _, e := range ents {
		info, _ := e.Info()
		var size int64
		if info != nil {
			size = info.Size()
		}
		out = append(out, map[string]any{"name": e.Name(), "path": filepath.Join(path, e.Name()), "dir": e.IsDir(), "size": size})
	}
	return out, nil
}

func (s *Service) FSRead(path string, offset, limit int) (string, error) {
	real, err := s.Workspace.Resolve(path)
	if err != nil {
		return "", errx.New(errx.KindScope, err.Error())
	}
	b, err := os.ReadFile(real)
	if err != nil {
		return "", err
	}
	if offset < 0 {
		offset = 0
	}
	if offset >= len(b) {
		return "", nil
	}
	if limit <= 0 || offset+limit > len(b) {
		limit = len(b) - offset
	}
	return string(b[offset : offset+limit]), nil
}

func (s *Service) blobPath(sha string) string {
	dir := s.BlobDir
	if dir == "" {
		dir = filepath.Join(config.NekomataHome(), "data", "blobs")
	}
	return filepath.Join(dir, sha[:2], sha[2:4], sha)
}

func (s *Service) BlobPut(blobID string, chunkIndex int, data []byte, eof bool, mime string) (map[string]any, error) {
	s.mu.Lock()
	if s.uploads == nil {
		s.uploads = map[string]*blobUpload{}
	}
	if blobID == "" {
		blobID = string(domain.NewID())
	}
	up := s.uploads[blobID]
	if up == nil {
		up = &blobUpload{parts: map[int][]byte{}}
		s.uploads[blobID] = up
	}
	if mime != "" {
		up.mime = mime
	}
	up.parts[chunkIndex] = append([]byte(nil), data...)
	if !eof {
		s.mu.Unlock()
		return map[string]any{"blob_id": blobID, "received_bytes": len(data)}, nil
	}
	keys := make([]int, 0, len(up.parts))
	for k := range up.parts {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	var buf []byte
	for i, k := range keys {
		if k != i {
			s.mu.Unlock()
			return nil, errx.InvalidConfig(fmt.Sprintf("missing chunk %d", i))
		}
		buf = append(buf, up.parts[k]...)
	}
	delete(s.uploads, blobID)
	s.mu.Unlock()
	sum := sha256.Sum256(buf)
	sha := hex.EncodeToString(sum[:])
	p := s.blobPath(sha)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(p, buf, 0600); err != nil {
		return nil, err
	}
	if s.R != nil {
		_ = s.R.st.UpsertBlob(context.Background(), sha, int64(len(buf)), up.mime)
		_ = s.R.st.BlobRef(context.Background(), sha, 1)
	}
	return map[string]any{"blob_id": blobID, "sha256": sha, "size": len(buf)}, nil
}

func (s *Service) BlobGet(sha string, offset, length int) ([]byte, bool, int64, error) {
	b, err := os.ReadFile(s.blobPath(sha))
	if err != nil {
		return nil, false, 0, errx.NotFound("blob not found")
	}
	total := int64(len(b))
	if offset < 0 {
		offset = 0
	}
	if offset >= len(b) {
		return nil, true, total, nil
	}
	end := len(b)
	if length > 0 && offset+length < end {
		end = offset + length
	}
	return b[offset:end], end >= len(b), total, nil
}

func (s *Service) DeviceList() []map[string]any {
	list, err := s.R.st.ListDevices(context.Background())
	if err != nil {
		return nil
	}
	out := make([]map[string]any, 0, len(list))
	for _, d := range list {
		out = append(out, map[string]any{
			"id": d.ID, "name": d.Name, "scopes": d.Scopes,
			"created_at": d.CreatedAt, "last_seen": d.LastSeen, "revoked": d.Revoked,
		})
	}
	return out
}

func (s *Service) DeviceRevoke(deviceID string) error {
	return s.R.st.RevokeDevice(context.Background(), deviceID)
}

func (s *Service) Usage(threadID string, limit int) ([]map[string]any, error) {
	list, err := s.R.st.ListUsage(context.Background(), threadID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list))
	for _, u := range list {
		unpriced := true
		if s.R != nil {
			unpriced = !s.R.Pricer.Priced(u.Model, u.Provider)
		}
		out = append(out, map[string]any{
			"id": u.ID, "thread_id": u.ThreadID, "turn_id": u.TurnID, "provider": u.Provider,
			"model": u.Model, "in_tok": u.InTok, "out_tok": u.OutTok,
			"cache_read": u.CacheRead, "cache_write": u.CacheWrite, "reasoning_tok": u.ReasoningTok,
			"cost_micro": u.CostMicro, "unpriced": unpriced,
			"latency_ms": u.LatencyMs, "created_at": u.CreatedAt,
		})
	}
	return out, nil
}

// ---- helpers ----

// RequestLog returns redacted provider snapshots (request inspector).
func (s *Service) RequestLog(threadID string) []map[string]any {
	if s.R == nil || s.R.Inspector == nil {
		return nil
	}
	list := s.R.Inspector.List(threadID)
	out := make([]map[string]any, 0, len(list))
	for _, x := range list {
		out = append(out, map[string]any{
			"thread_id": x.ThreadID, "turn_id": x.TurnID, "provider": x.Provider,
			"model": x.Model, "req_hash": x.ReqHash, "redacted_req": x.RedactedReq,
			"resp_head": x.RespHead, "usage": x.Usage, "latency_ms": x.LatencyMs, "at": x.At,
		})
	}
	return out
}

func toAPIThread(t domain.Thread) api.Thread {
	return api.Thread{
		ID: t.ID, ProjectID: t.ProjectID, Title: t.Title,
		ParentThreadID: t.ParentThreadID, ForkAtSeq: t.ForkAtSeq,
		MemoryMode: t.MemoryMode, LastSeq: t.LastSeq, Archived: t.Archived,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
}

func toAPIItem(it domain.Item) api.Item {
	var mr string
	if it.ModelRole != "" {
		mr = string(it.ModelRole)
	}
	return api.Item{
		ID: it.ID, ThreadID: it.ThreadID, Seq: it.Seq, TurnID: it.TurnID,
		Kind: it.Kind, Origin: string(it.Origin), ModelRole: mr,
		Vis: it.Vis, Status: it.Status, SupersededBy: it.SupersededBy,
		AnchorSeq: it.AnchorSeq, AnchorAfter: it.AnchorAfter,
		Payload: it.Payload, ProviderData: it.ProviderData, CreatedAt: it.CreatedAt,
	}
}

func deepCopyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

func mergeAnyMaps(a, b map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		if am, ok := out[k].(map[string]any); ok {
			if bm, ok2 := v.(map[string]any); ok2 {
				out[k] = mergeAnyMaps(am, bm)
				continue
			}
		}
		out[k] = v
	}
	return out
}

func memoryMaps(list []memory.Entry) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, e := range list {
		out = append(out, map[string]any{
			"id": e.ID, "scope": string(e.Scope), "scope_id": e.ScopeID, "kind": e.Kind,
			"content": e.Content, "tags": e.Tags, "status": e.Status, "pinned": e.Pinned,
			"created_at": e.CreatedAt, "updated_at": e.UpdatedAt, "use_count": e.UseCount,
		})
	}
	return out
}

var _ = strings.TrimSpace
