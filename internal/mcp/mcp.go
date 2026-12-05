package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Server is one configured MCP endpoint (Plan 09 S2).
// All fields are guarded by Manager.mu; Server carries no lock itself.
type Server struct {
	ID             string
	Transport      string // stdio|http
	URL            string
	Command        string
	Args           []string
	Env            []string
	CWD            string
	Headers        map[string]string
	StartupTimeout string
	ToolTimeout    string
	Approval       string // ask|always_allow
	ToolsAllow     []string
	ToolsDeny      []string
	Enabled        bool
	Status         string // disabled|starting|ready|auth_required|failed
	LastError      string
	Scope          string // global|project
	// Auth selects none|bearer|oauth (Plan 09 §2); OAuth carries the IdP
	// wiring for auth == "oauth" (Plan 09 §6, from [mcp.servers.<id>.oauth]).
	Auth           string
	OAuth          OAuthConfig
	toolCache      []ToolDef
	resourceCache []ResourceDef
	promptCache   []PromptDef
	wireToReal    map[string]string
}

// ToolDef is one remote tool.
type ToolDef struct {
	Name        string
	Description string
	Schema      string
}

// Client is the injectable transport (real SDK client or fake, Plan 09 S1).
type Client interface {
	ListTools(ctx context.Context) ([]ToolDef, error)
	CallTool(ctx context.Context, name string, args string) (string, error)
}

// DefaultAppCSP is the restrictive content policy advertised with mcp/app
// events (Plan 09 §5). The UI sandbox WebView enforces it and may tighten
// further; Core never relaxes it.
const DefaultAppCSP = "default-src 'none'"

// IsAppResource reports whether a resource pull should fan out an mcp/app
// event: ui://-schemed HTML documents destined for the UI sandbox WebView.
func IsAppResource(uri, mime string) bool {
	if !strings.HasPrefix(uri, "ui://") {
		return false
	}
	m := mime
	if i := strings.IndexByte(m, ';'); i >= 0 {
		m = m[:i]
	}
	return strings.TrimSpace(strings.ToLower(m)) == "text/html"
}

// ResourceDef is one remotely readable blob (Plan 09 §4: `@` reference or
// on-demand resources/read; content is always wrapped as untrusted data).
type ResourceDef struct {
	URI         string
	Name        string
	Description string
	MIME        string
}

// PromptDef is one slash-command template (Plan 09 §4: /mcp.server.prompt).
type PromptDef struct {
	Name        string
	Description string
	Args        []PromptArg
}

// PromptArg is one named prompt parameter.
type PromptArg struct {
	Name        string
	Description string
	Required    bool
}

// ResourceClient is optionally implemented by transports that support
// resources/list + resources/read. Manager probes it via type assertion so
// tool-only fakes keep working unchanged.
type ResourceClient interface {
	Client
	ListResources(ctx context.Context) ([]ResourceDef, error)
	ReadResource(ctx context.Context, uri string) (string, error)
}

// PromptClient is optionally implemented by transports that support
// prompts/list + prompts/get (same backward-compatible probing).
type PromptClient interface {
	Client
	ListPrompts(ctx context.Context) ([]PromptDef, error)
	GetPrompt(ctx context.Context, name string, args string) (string, error)
}

// Manager owns server lifecycle + namespaced registry (Plan 09 S3-S4).
type Manager struct {
	mu         sync.Mutex
	servers    map[string]*Server
	clients    map[string]Client
	generation int64 // bumped when any directory changes (new-Turn snapshot)
	pending    map[string]*OAuthPending
	// RefreshFunc performs an off-band token refresh (installed by core:
	// secrets + HTTP live outside Manager's dependency boundary). Nil
	// disables auto-refresh; failures keep the old token so the server's
	// own 401 surfaces the problem.
	RefreshFunc func(ctx context.Context, server string, cfg OAuthConfig) (Token, error)
	tokenExpiry map[string]int64 // server -> access-token expiry unix ms (absent = unknown)
	refreshCool map[string]int64 // server -> last refresh attempt unix ms
}

// refreshSkewMs refreshes ahead of expiry; refreshCooldownMs bounds herd
// retries to one attempt per server per minute.
const (
	refreshSkewMs     = int64(60000)
	refreshCooldownMs = int64(60000)
)

// OAuthPending is one in-flight device authorization (Plan 09 §6).
type OAuthPending struct {
	Server      string
	DC          DeviceCode
	ExpiresAtMs int64
	LastPollMs  int64
	IntervalSec int64
}

func NewManager() *Manager {
	return &Manager{servers: map[string]*Server{}, clients: map[string]Client{}, pending: map[string]*OAuthPending{}, tokenExpiry: map[string]int64{}, refreshCool: map[string]int64{}}
}

func (m *Manager) Add(s Server, c Client) {
	if s.Approval == "" {
		s.Approval = "ask" // default ask (Plan 09 S4)
	}
	if s.Status == "" {
		if s.Enabled {
			s.Status = "starting"
		} else {
			s.Status = "disabled"
		}
	}
	s.wireToReal = map[string]string{}
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := s
	m.servers[s.ID] = &cp
	if c != nil {
		m.clients[s.ID] = c
	}
}

func (m *Manager) SetStatus(id, status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.servers[id]; ok {
		s.Status = status
		if status == "ready" || status == "disabled" {
			s.LastError = ""
		}
	}
}

func (m *Manager) setFailed(id string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.servers[id]; ok {
		s.Status = "failed"
		if err != nil {
			s.LastError = err.Error()
		}
	}
}

// Remove deletes a server and its client/cache from the manager.
func (m *Manager) Remove(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.servers, id)
	delete(m.clients, id)
	delete(m.pending, id)
	m.generation++
}

// Refresh pulls tool lists (new-Turn snapshot semantics: caller swaps registries per Turn).
func (m *Manager) Refresh(ctx context.Context) error {
	m.mu.Lock()
	type job struct {
		id string
		s  *Server
		c  Client
	}
	var jobs []job
	for id, s := range m.servers {
		jobs = append(jobs, job{id, s, m.clients[id]})
	}
	m.mu.Unlock()
	for _, j := range jobs {
		m.mu.Lock()
		enabled, status := j.s.Enabled, j.s.Status
		m.mu.Unlock()
		if j.c == nil || !enabled || (status != "ready" && status != "starting") {
			continue
		}
		tools, err := j.c.ListTools(ctx)
		if err != nil {
			m.setFailed(j.id, err)
			continue
		}
		filtered := filterTools(tools, j.s.ToolsAllow, j.s.ToolsDeny)
		// Resources/prompts are best-effort: tool-only transports and fakes
		// simply do not implement them (Plan 09 §4, backward compatible).
		var resources []ResourceDef
		if rc, ok := j.c.(ResourceClient); ok {
			if rlist, rerr := rc.ListResources(ctx); rerr == nil {
				resources = rlist
			}
		}
		var prompts []PromptDef
		if pc, ok := j.c.(PromptClient); ok {
			if plist, perr := pc.ListPrompts(ctx); perr == nil {
				prompts = plist
			}
		}
		m.mu.Lock()
		changed := dirChanged(j.s.toolCache, filtered) ||
			resChanged(j.s.resourceCache, resources) ||
			promptChanged(j.s.promptCache, prompts)
		j.s.toolCache = filtered
		j.s.resourceCache = resources
		j.s.promptCache = prompts
		for _, t := range filtered {
			j.s.wireToReal[WireName(j.id, t.Name)] = t.Name
		}
		if changed {
			m.generation++
		}
		j.s.Status = "ready"
		j.s.LastError = ""
		m.mu.Unlock()
	}
	return nil
}

// Tools returns the merged namespaced directory: mcp__server__tool.
func (m *Manager) Tools() []NamespacedTool {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []NamespacedTool
	for _, s := range m.servers {
		if !s.Enabled || s.Status != "ready" {
			continue
		}
		for _, t := range s.toolCache {
			out = append(out, NamespacedTool{
				Wire: WireName(s.ID, t.Name), Server: s.ID, Real: t.Name,
				Description: t.Description, NeedsApproval: s.Approval == "ask",
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Wire < out[j].Wire })
	return out
}

// NamespacedTool is one registry entry.
type NamespacedTool struct {
	Wire          string
	Server        string
	Real          string
	Description   string
	NeedsApproval bool // ask => serial (Plan 07 S1)
}

// WireName cleans per the frozen rule (lowercase, illegal->_, >64 truncate+hash).
func WireName(server, tool string) string {
	return CleanName("mcp__" + server + "__" + tool)
}

// CleanName mirrors tool.CleanName without importing tool (dependency rule).
func CleanName(name string) string {
	lower := strings.ToLower(name)
	var b strings.Builder
	for _, r := range lower {
		if (r >= 97 && r <= 122) || (r >= 48 && r <= 57) || r == 95 {
			b.WriteRune(r)
		} else {
			b.WriteRune(95)
		}
	}
	s := b.String()
	if len(s) <= 64 {
		return s
	}
	sum := sha256.Sum256([]byte(name))
	return s[:56] + "_" + hex.EncodeToString(sum[:])[:7]
}

// RealName resolves wire->real for dispatch.
func (m *Manager) RealName(wire string) (server, real string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, s := range m.servers {
		if r, ok2 := s.wireToReal[wire]; ok2 {
			return id, r, true
		}
	}
	return "", "", false
}

func filterTools(tools []ToolDef, allow, deny []string) []ToolDef {
	var out []ToolDef
	for _, t := range tools {
		denied := false
		for _, p := range deny {
			if ok, _ := filepath.Match(p, t.Name); ok {
				denied = true
				break
			}
		}
		if denied {
			continue
		}
		if len(allow) > 0 {
			ok := false
			for _, p := range allow {
				if m, _ := filepath.Match(p, t.Name); m {
					ok = true
					break
				}
			}
			if !ok {
				continue
			}
		}
		out = append(out, t)
	}
	return out
}

var _ = fmt.Sprint

// Generation reports the directory version; agent snapshots per Turn (Plan 09 S3).
func (m *Manager) Generation() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.generation
}

func (m *Manager) bumpGeneration() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.generation++
}

func dirChanged(a, b []ToolDef) bool {
	if len(a) != len(b) {
		return true
	}
	for i := range a {
		if a[i].Name != b[i].Name {
			return true
		}
	}
	return false
}

func resChanged(a, b []ResourceDef) bool {
	if len(a) != len(b) {
		return true
	}
	for i := range a {
		if a[i].URI != b[i].URI {
			return true
		}
	}
	return false
}

func promptChanged(a, b []PromptDef) bool {
	if len(a) != len(b) {
		return true
	}
	for i := range a {
		if a[i].Name != b[i].Name {
			return true
		}
	}
	return false
}

// NamespacedResource is one @-referenceable remote blob (Plan 09 §4).
type NamespacedResource struct {
	Server      string
	URI         string
	Name        string
	Description string
	MIME        string
}

// NamespacedPrompt is one slash-command template (/mcp.server.prompt).
type NamespacedPrompt struct {
	Server      string
	Name        string
	Description string
	Args        []PromptArg
}

// Resources returns the merged per-server resource directory (name-sorted).
func (m *Manager) Resources() []NamespacedResource {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []NamespacedResource
	for _, s := range m.servers {
		if !s.Enabled || s.Status != "ready" {
			continue
		}
		for _, r := range s.resourceCache {
			out = append(out, NamespacedResource{
				Server: s.ID, URI: r.URI, Name: r.Name,
				Description: r.Description, MIME: r.MIME,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Server != out[j].Server {
			return out[i].Server < out[j].Server
		}
		return out[i].URI < out[j].URI
	})
	return out
}

// Prompts returns the merged per-server prompt directory (name-sorted).
func (m *Manager) Prompts() []NamespacedPrompt {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []NamespacedPrompt
	for _, s := range m.servers {
		if !s.Enabled || s.Status != "ready" {
			continue
		}
		for _, p := range s.promptCache {
			out = append(out, NamespacedPrompt{
				Server: s.ID, Name: p.Name,
				Description: p.Description, Args: p.Args,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Server != out[j].Server {
			return out[i].Server < out[j].Server
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// ReadResource fetches one resource body via the owning server. Output is
// wrapped as untrusted data (Plan 09 §7: same EscapeFragment treatment as
// tool results).
func (m *Manager) ReadResource(ctx context.Context, server, uri string) (string, error) {
	m.maybeRefresh(ctx, server)
	m.mu.Lock()
	s, ok := m.servers[server]
	c := m.clients[server]
	m.mu.Unlock()
	if !ok || s == nil {
		return "", fmt.Errorf("mcp server not found: %s", server)
	}
	if !s.Enabled || s.Status != "ready" {
		return "", fmt.Errorf("mcp server unavailable: %s", server)
	}
	rc, ok := c.(ResourceClient)
	if !ok || rc == nil {
		return "", fmt.Errorf("mcp server has no resources: %s", server)
	}
	out, err := rc.ReadResource(ctx, uri)
	if err != nil {
		return "", err
	}
	return safeFragment(out), nil
}

// GetPrompt renders one prompt template via the owning server. Output is
// wrapped as untrusted data (Plan 09 §7).
func (m *Manager) GetPrompt(ctx context.Context, server, name, args string) (string, error) {
	m.maybeRefresh(ctx, server)
	m.mu.Lock()
	s, ok := m.servers[server]
	c := m.clients[server]
	m.mu.Unlock()
	if !ok || s == nil {
		return "", fmt.Errorf("mcp server not found: %s", server)
	}
	if !s.Enabled || s.Status != "ready" {
		return "", fmt.Errorf("mcp server unavailable: %s", server)
	}
	pc, ok := c.(PromptClient)
	if !ok || pc == nil {
		return "", fmt.Errorf("mcp server has no prompts: %s", server)
	}
	out, err := pc.GetPrompt(ctx, name, args)
	if err != nil {
		return "", err
	}
	return safeFragment(out), nil
}

// StartAll lazily connects every enabled configured server whose client is
// absent, then refreshes the tool directory (Plan 09 §3).
func (m *Manager) StartAll(ctx context.Context) error {
	m.mu.Lock()
	type job struct {
		id string
		s  Server
	}
	var jobs []job
	for id, s := range m.servers {
		if _, ok := m.clients[id]; ok {
			continue
		}
		if !s.Enabled {
			continue
		}
		jobs = append(jobs, job{id, *s})
	}
	m.mu.Unlock()
	for _, j := range jobs {
		m.SetStatus(j.id, "starting")
		client, err := dialServer(ctx, j.id, j.s)
		if err != nil {
			m.setFailed(j.id, err)
			continue
		}
		m.mu.Lock()
		m.clients[j.id] = client
		m.mu.Unlock()
	}
	return m.Refresh(ctx)
}

// SetEnabled flips a server live (NMP mcp/setEnabled, admin). Disabling
// takes effect immediately (every read path checks Enabled under lock);
// enabling connects with StartAll semantics and best-effort refreshes,
// so the toggle needs no Core restart.
func (m *Manager) SetEnabled(ctx context.Context, id string, enabled bool) error {
	m.mu.Lock()
	s, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("mcp server not found: %s", id)
	}
	s.Enabled = enabled
	if !enabled {
		s.Status = "disabled"
		s.LastError = ""
		s.toolCache = nil
		delete(m.clients, id)
		m.mu.Unlock()
		return nil
	}
	if _, ok := m.clients[id]; ok {
		s.Status = "starting"
		m.mu.Unlock()
		return m.Refresh(ctx)
	}
	cp := *s
	m.mu.Unlock()
	m.SetStatus(id, "starting")
	client, err := dialServer(ctx, id, cp)
	if err != nil {
		m.setFailed(id, err)
		return err
	}
	m.mu.Lock()
	m.clients[id] = client
	m.mu.Unlock()
	return m.Refresh(ctx)
}

func dialServer(ctx context.Context, id string, s Server) (Client, error) {
	timeout := parseDuration(s.StartupTimeout, 10*time.Second)
	if s.Command != "" {
		return StartStdio(ctx, s.Command, s.Args, s.Env, s.CWD, timeout)
	}
	if s.URL != "" {
		return &HTTPClient{URL: s.URL, Headers: s.Headers, Timeout: parseDuration(s.ToolTimeout, 60*time.Second)}, nil
	}
	return nil, fmt.Errorf("mcp %s: no command/url", id)
}

func parseDuration(s string, def time.Duration) time.Duration {
	if s == "" {
		return def
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d
	}
	return def
}

// Servers reports status for NMP mcp/list (Plan 09 §3).
func (m *Manager) Servers() []map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]map[string]any, 0, len(m.servers))
	for id, s := range m.servers {
		out = append(out, map[string]any{
			"server": id, "transport": s.Transport, "status": s.Status,
			"enabled": s.Enabled, "approval": s.Approval, "auth": s.Auth,
			"url": s.URL, "command": s.Command, "args": append([]string(nil), s.Args...),
			"cwd": s.CWD, "startup_timeout": s.StartupTimeout, "tool_timeout": s.ToolTimeout,
			"tools_allow": append([]string(nil), s.ToolsAllow...),
			"tools_deny": append([]string(nil), s.ToolsDeny...),
			"scope": s.Scope, "error": s.LastError,
			"tools": len(s.toolCache),
			"resources": len(s.resourceCache), "prompts": len(s.promptCache),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["server"].(string) < out[j]["server"].(string) })
	return out
}

// ToolList returns detailed tool entries for one server (or all if server == "").
func (m *Manager) ToolList(server string) []map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []map[string]any{}
	for id, s := range m.servers {
		if server != "" && id != server {
			continue
		}
		for _, t := range s.toolCache {
			out = append(out, map[string]any{
				"server": id, "name": t.Name, "wire": WireName(id, t.Name),
				"description": t.Description, "schema": t.Schema,
				"needs_approval": s.Approval == "ask",
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i]["server"].(string) != out[j]["server"].(string) {
			return out[i]["server"].(string) < out[j]["server"].(string)
		}
		return out[i]["name"].(string) < out[j]["name"].(string)
	})
	return out
}

// Test dials (or re-dials) a single server and refreshes its directory,
// returning live status, latency, counts, and any error.
func (m *Manager) Test(ctx context.Context, id string) (map[string]any, error) {
	m.mu.Lock()
	s, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("mcp server not found: %s", id)
	}
	cp := *s
	existing := m.clients[id]
	m.mu.Unlock()

	start := time.Now()
	if existing == nil {
		m.SetStatus(id, "starting")
		client, err := dialServer(ctx, id, cp)
		if err != nil {
			m.setFailed(id, err)
			return map[string]any{
				"server": id, "ok": false, "status": "failed",
				"error": err.Error(), "latency_ms": time.Since(start).Milliseconds(),
			}, nil
		}
		m.mu.Lock()
		m.clients[id] = client
		existing = client
		m.mu.Unlock()
	}
	tools, err := existing.ListTools(ctx)
	if err != nil {
		m.setFailed(id, err)
		return map[string]any{
			"server": id, "ok": false, "status": "failed",
			"error": err.Error(), "latency_ms": time.Since(start).Milliseconds(),
		}, nil
	}
	filtered := filterTools(tools, cp.ToolsAllow, cp.ToolsDeny)
	var resources []ResourceDef
	if rc, ok := existing.(ResourceClient); ok {
		if rlist, rerr := rc.ListResources(ctx); rerr == nil {
			resources = rlist
		}
	}
	var prompts []PromptDef
	if pc, ok := existing.(PromptClient); ok {
		if plist, perr := pc.ListPrompts(ctx); perr == nil {
			prompts = plist
		}
	}
	m.mu.Lock()
	if srv, ok := m.servers[id]; ok {
		srv.toolCache = filtered
		srv.resourceCache = resources
		srv.promptCache = prompts
		srv.wireToReal = map[string]string{}
		for _, t := range filtered {
			srv.wireToReal[WireName(id, t.Name)] = t.Name
		}
		srv.Status = "ready"
		srv.LastError = ""
		m.generation++
	}
	m.mu.Unlock()
	return map[string]any{
		"server": id, "ok": true, "status": "ready",
		"tools": len(filtered), "resources": len(resources), "prompts": len(prompts),
		"latency_ms": time.Since(start).Milliseconds(),
	}, nil
}

// GetServer returns a copy of one server's config (OAuth wiring included).
func (m *Manager) GetServer(id string) (Server, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.servers[id]
	if !ok {
		return Server{}, false
	}
	return *s, true
}

// GetDriver returns the client for a server (restart/test bridges).
func (m *Manager) GetDriver(id string) (Client, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.clients[id]
	return c, ok
}

// SetClient replaces a server's driver and marks it restarting.
func (m *Manager) SetClient(id string, c Client) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.servers[id]
	if !ok {
		return fmt.Errorf("mcp server not found: %s", id)
	}
	m.clients[id] = c
	s.Status = "starting"
	s.toolCache = nil
	s.wireToReal = map[string]string{}
	return nil
}

// Restart marks a server for lazy re-initialization (Plan 09 §3).
func (m *Manager) Restart(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.servers[id]
	if !ok {
		return fmt.Errorf("mcp server not found: %s", id)
	}
	s.Status = "starting"
	s.toolCache = nil
	s.wireToReal = map[string]string{}
	delete(m.clients, id)
	m.generation++
	return nil
}

// SetAuthHeader installs a bearer token for a server: future clients inherit
// it via the stored headers and a live HTTP client is updated in place.
// Stdio servers have no HTTP transport and only keep the stored value.
func (m *Manager) SetAuthHeader(server, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.servers[server]
	if !ok {
		return fmt.Errorf("mcp server not found: %s", server)
	}
	if s.Headers == nil {
		s.Headers = map[string]string{}
	}
	s.Headers["Authorization"] = value
	if hc, ok := m.clients[server].(*HTTPClient); ok && hc != nil {
		hc.SetAuthHeader(value)
	}
	return nil
}

// SetOAuthPending records an in-flight device authorization.
func (m *Manager) SetOAuthPending(p *OAuthPending) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending == nil {
		m.pending = map[string]*OAuthPending{}
	}
	cp := *p
	m.pending[p.Server] = &cp
}

// OAuthPending returns a copy of the in-flight authorization, if any.
func (m *Manager) OAuthPending(server string) (OAuthPending, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.pending[server]
	if !ok {
		return OAuthPending{}, false
	}
	return *p, true
}

// TouchOAuthPoll records a poll attempt, optionally backing the interval off
// (RFC 8628 slow_down adds 5s).
func (m *Manager) TouchOAuthPoll(server string, extraIntervalSec int64, nowMs int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.pending[server]; ok {
		p.LastPollMs = nowMs
		p.IntervalSec += extraIntervalSec
	}
}

// ClearOAuthPending drops the in-flight authorization (terminal states).
func (m *Manager) ClearOAuthPending(server string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.pending, server)
}

// NoteTokenExpiry records (or clears, when <= 0) the access-token expiry the
// last token grant reported. Only tracked servers auto-refresh.
func (m *Manager) NoteTokenExpiry(server string, expiresAtMs int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tokenExpiry == nil {
		m.tokenExpiry = map[string]int64{}
	}
	if expiresAtMs > 0 {
		m.tokenExpiry[server] = expiresAtMs
	} else {
		delete(m.tokenExpiry, server)
	}
}

// TokenExpiry reports the tracked expiry, if any.
func (m *Manager) TokenExpiry(server string) (int64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	exp, ok := m.tokenExpiry[server]
	return exp, ok
}

// maybeRefresh performs a best-effort lazy refresh for oauth servers whose
// tracked token is past (skew-adjusted) expiry. It never holds the lock
// across network I/O; at most one attempt per server per cooldown window
// fires, and failures keep the old token.
func (m *Manager) maybeRefresh(ctx context.Context, server string) {
	m.mu.Lock()
	s, ok := m.servers[server]
	if !ok || s.Auth != "oauth" || m.RefreshFunc == nil {
		m.mu.Unlock()
		return
	}
	exp, tracked := m.tokenExpiry[server]
	now := time.Now().UTC().UnixMilli()
	if !tracked || exp <= 0 || now < exp-refreshSkewMs {
		m.mu.Unlock()
		return
	}
	if now-m.refreshCool[server] < refreshCooldownMs {
		m.mu.Unlock()
		return
	}
	if m.refreshCool == nil {
		m.refreshCool = map[string]int64{}
	}
	m.refreshCool[server] = now
	fn, cfg := m.RefreshFunc, s.OAuth
	m.mu.Unlock()
	tok, err := fn(ctx, server, cfg)
	if err != nil {
		return
	}
	scheme := tok.TokenType
	if scheme == "" {
		scheme = "Bearer"
	}
	_ = m.SetAuthHeader(server, scheme+" "+tok.AccessToken)
	if tok.ExpiresInSec > 0 {
		m.NoteTokenExpiry(server, time.Now().UTC().UnixMilli()+tok.ExpiresInSec*1000)
	} else {
		m.NoteTokenExpiry(server, 0)
	}
}

// Call invokes one namespaced MCP tool with fragment-safe output (Plan 09 §7).
func (m *Manager) Call(ctx context.Context, wire string, args string) (string, error) {
	server, real, ok := m.RealName(wire)
	if !ok {
		return "", fmt.Errorf("unknown mcp tool: %s", wire)
	}
	m.maybeRefresh(ctx, server)
	m.mu.Lock()
	c := m.clients[server]
	m.mu.Unlock()
	if c == nil {
		return "", fmt.Errorf("mcp server unavailable: %s", server)
	}
	out, err := c.CallTool(ctx, real, args)
	if err != nil {
		return "", err
	}
	return safeFragment(out), nil
}

func safeFragment(s string) string {
	s = strings.ReplaceAll(s, "<nekomata:", "<nekomata&#58;")
	s = strings.ReplaceAll(s, "</nekomata", "</nekomata&#58;")
	return s
}
