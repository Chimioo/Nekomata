package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"nekomata/internal/config"
	"nekomata/internal/errx"
	"nekomata/internal/mcp"
	"nekomata/internal/tool"
)

var mcpIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (s *Service) MCPList() []map[string]any {
	if s.MCP == nil {
		return nil
	}
	return s.MCP.Servers()
}

func (s *Service) MCPToolList(server string) []map[string]any {
	if s.MCP == nil {
		return nil
	}
	return s.MCP.ToolList(server)
}

func (s *Service) MCPRestart(server string) error {
	if s.MCP == nil {
		return errx.InvalidConfig("mcp manager unavailable")
	}
	if err := s.MCP.Restart(server); err != nil {
		return errx.NotFound(err.Error())
	}
	s.SyncMCPTools()
	return nil
}

func (s *Service) MCPTest(ctx context.Context, server string) (map[string]any, error) {
	if s.MCP == nil {
		return nil, errx.InvalidConfig("mcp manager unavailable")
	}
	if server == "" {
		return nil, errx.InvalidConfig("server is required")
	}
	res, err := s.MCP.Test(ctx, server)
	if err != nil {
		return nil, errx.NotFound(err.Error())
	}
	s.SyncMCPTools()
	return res, nil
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
	s.SyncMCPTools()
	return nil
}

// MCPSave validates and persists mcp.servers.<server> and hot-reloads the
// MCP manager + tool registry without a Core restart.
func (s *Service) MCPSave(ctx context.Context, server string, cfgMap map[string]any) (int64, error) {
	if s.Cfg == nil {
		return 0, errx.InvalidConfig("config service unavailable")
	}
	if !mcpIDRe.MatchString(server) {
		return 0, errx.InvalidConfig("mcp server id must match [A-Za-z0-9_-]{1,64}")
	}
	if cfgMap == nil {
		return 0, errx.InvalidConfig("config is required")
	}
	transport, _ := cfgMap["transport"].(string)
	cmd, _ := cfgMap["command"].(string)
	u, _ := cfgMap["url"].(string)
	if transport == "" {
		if cmd != "" {
			transport = "stdio"
		} else if u != "" {
			transport = "http"
		}
		cfgMap["transport"] = transport
	}
	if transport != "stdio" && transport != "http" {
		return 0, errx.InvalidConfig("transport must be stdio or http")
	}
	if transport == "stdio" && strings.TrimSpace(cmd) == "" {
		return 0, errx.InvalidConfig("command is required for stdio transport")
	}
	if transport == "http" && strings.TrimSpace(u) == "" {
		return 0, errx.InvalidConfig("url is required for http transport")
	}
	scope, _ := cfgMap["scope"].(string)
	path := s.Cfg.GlobalPath()
	if scope == "project" {
		if !s.Trusted {
			return 0, errx.InvalidConfig("cannot save project mcp in untrusted workspace")
		}
		if pp := s.Cfg.ProjectPath(); pp != "" {
			path = pp
		}
	}
	if path == "" {
		return 0, errx.InvalidConfig("config path unavailable")
	}
	if err := config.WriteMCPServer(path, server, cfgMap); err != nil {
		return 0, err
	}
	if err := s.Cfg.Reload(); err != nil {
		return 0, err
	}
	if err := s.SyncMCP(ctx); err != nil {
		return 0, err
	}
	return s.Cfg.Version(), nil
}

// MCPDelete removes mcp.servers.<server> from config and live MCP manager.
func (s *Service) MCPDelete(server string) (int64, error) {
	if s.Cfg == nil {
		return 0, errx.InvalidConfig("config service unavailable")
	}
	if !mcpIDRe.MatchString(server) {
		return 0, errx.InvalidConfig("mcp server id must match [A-Za-z0-9_-]{1,64}")
	}
	if gp := s.Cfg.GlobalPath(); gp != "" {
		if err := config.DeleteMCPServer(gp, server); err != nil {
			return 0, err
		}
	}
	if s.Trusted {
		if pp := s.Cfg.ProjectPath(); pp != "" {
			_ = config.DeleteMCPServer(pp, server)
		}
	}
	if err := s.Cfg.Reload(); err != nil {
		return 0, err
	}
	if s.MCP != nil {
		s.MCP.Remove(server)
	}
	s.SyncMCPTools()
	return s.Cfg.Version(), nil
}

// SyncMCP reconciles the live MCP manager with the current config.
func (s *Service) SyncMCP(ctx context.Context) error {
	if s.Cfg == nil || s.MCP == nil {
		return nil
	}
	cfg := s.Cfg.Read()
	for _, existing := range s.MCP.Servers() {
		name, _ := existing["server"].(string)
		if name != "" {
			if _, ok := cfg.MCP.Servers[name]; !ok {
				s.MCP.Remove(name)
			}
		}
	}
	for name, mc := range cfg.MCP.Servers {
		if !s.Trusted && mc.Scope != "global" {
			continue
		}
		srv := mcp.Server{
			ID: name, Transport: mc.Transport, URL: mc.URL, Command: mc.Command,
			Args: mc.Args, Env: mc.Env, CWD: mc.CWD, Headers: mc.Headers,
			StartupTimeout: mc.StartupTimeout, ToolTimeout: mc.ToolTimeout,
			Approval: mc.Approval, Enabled: mc.Enabled, Auth: mc.Auth,
			Scope: mc.Scope, ToolsAllow: mc.Tools.Allow, ToolsDeny: mc.Tools.Deny,
			OAuth: mcp.OAuthConfig{
				ClientID: mc.OAuth.ClientID, Scopes: mc.OAuth.Scopes,
				DeviceAuthURL: mc.OAuth.DeviceURL, TokenURL: mc.OAuth.TokenURL,
				AuthURL: mc.OAuth.AuthURL,
			},
		}
		s.MCP.Add(srv, nil)
	}
	_ = s.MCP.StartAll(ctx)
	s.SyncMCPTools()
	return nil
}

// SyncMCPTools updates the runtime tool registry to match live MCP servers.
func (s *Service) SyncMCPTools() {
	if s.R == nil || s.R.tools == nil || s.MCP == nil {
		return
	}
	if dyn, ok := s.R.tools.(*tool.DynamicRegistry); ok {
		dyn.UnregisterWhere(func(t tool.Tool) bool {
			return t.MCPServer != "" || strings.HasPrefix(t.Name, "mcp_")
		})
	}
	for _, t := range s.MCP.Tools() {
		wire := t.Wire
		_ = s.R.tools.Register(tool.Tool{
			Name: wire, Description: t.Description, OpenWorld: true,
			NeedsApproval: t.NeedsApproval, MCPServer: t.Server, MCPTool: t.Real,
		}, func(ctx context.Context, c tool.Call) (tool.Result, error) {
			out, err := s.MCP.Call(ctx, c.Name, c.ArgsJSON)
			if err != nil {
				return tool.Result{CallID: c.CallID, Name: c.Name, OK: false, Error: err.Error()}, nil
			}
			return tool.Result{CallID: c.CallID, Name: c.Name, OK: true, Text: out}, nil
		})
	}
	_ = RegisterMCPResourceTools(s.R.tools, s.MCP)
}

// MCPCall invokes one namespaced MCP tool via the manager (admin-gated at the
// gateway; output is fragment-escaped by the manager).
func (s *Service) MCPCall(server, tool, args string) (string, error) {
	if s.MCP == nil {
		return "", errx.InvalidConfig("mcp manager unavailable")
	}
	if server == "" || tool == "" {
		return "", errx.InvalidConfig("server and tool are required")
	}
	return s.MCP.Call(context.Background(), mcp.WireName(server, tool), args)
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
// tracking, clears the pending flow and announces readiness. Secrets live in
// Mem and, when a secret dir is configured, are mirrored to 0600 files so a
// Core restart keeps the grant (rehydrated at boot).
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
		s.persistOAuthTriple(server)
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
	if s.Secrets.Dir == "" {
		return
	}
	for _, k := range []string{"mcp:" + server, "mcp:" + server + ":refresh", "mcp:" + server + ":expires_at_ms"} {
		_ = os.Remove(filepath.Join(s.Secrets.Dir, k))
	}
}

// persistOAuthTriple mirrors Mem to 0600 files (best-effort; Mem stays
// authoritative so OAuth never blocks on disk IO).
func (s *Service) persistOAuthTriple(server string) {
	if s.Secrets == nil || s.Secrets.Dir == "" {
		return
	}
	if err := os.MkdirAll(s.Secrets.Dir, 0700); err != nil {
		return
	}
	for _, k := range []string{"mcp:" + server, "mcp:" + server + ":refresh", "mcp:" + server + ":expires_at_ms"} {
		v, ok := s.Secrets.Mem[k]
		if !ok {
			_ = os.Remove(filepath.Join(s.Secrets.Dir, k))
			continue
		}
		tmp := filepath.Join(s.Secrets.Dir, k+".tmp")
		if err := os.WriteFile(tmp, []byte(v), 0600); err != nil {
			continue
		}
		_ = os.Rename(tmp, filepath.Join(s.Secrets.Dir, k))
	}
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
