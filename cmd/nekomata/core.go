package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"nekomata/internal/agent"
	"nekomata/internal/config"
	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/errx"
	"nekomata/internal/exec"
	"nekomata/internal/hook"
	"nekomata/internal/mcp"
	"nekomata/internal/memory"
	"nekomata/internal/obs"
	"nekomata/internal/perm"
	"nekomata/internal/provider"
	"nekomata/internal/sandbox"
	"nekomata/internal/skill"
	"nekomata/internal/store"
	"nekomata/internal/tool"
	"nekomata/internal/workspace"
)

type coreBuild struct {
	St          store.Store
	Eng         ctxeng.Engine
	Rt          *agent.Runtime
	Svc         *agent.Service
	Cfg         *config.Service
	Secrets     *config.SecretStore
	MCP         *mcp.Manager
	Mem         *memory.Service
	Skills      []skill.Skill
	Hooks       []hook.Hook
	ProjectRoot string
	Home        string
	SkillRoots  []skill.Root
	Elicitor    *elicitorSlot
}

func nekomataHome() string {
	if v := os.Getenv("NEKOMATA_HOME"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".nekomata")
}

func buildCore(projectRoot string) (*coreBuild, error) {
	home := nekomataHome()
	_ = os.MkdirAll(filepath.Join(home, "data"), 0700)
	globalCfg := filepath.Join(home, "config.toml")
	projectCfg := filepath.Join(projectRoot, ".nekomata", "config.toml")
	if _, err := os.Stat(projectCfg); os.IsNotExist(err) {
		if alt := filepath.Join(projectRoot, "config.toml"); fileExists(alt) {
			projectCfg = alt
		}
	}
	cfgSvc, err := config.NewService(globalCfg, projectCfg)
	if err != nil {
		return nil, err
	}
	cfg := cfgSvc.Read()
	secrets := &config.SecretStore{Dir: filepath.Join(home, "secrets"), Mem: map[string]string{}}

	dbPath := filepath.Join(home, "data", "nekomata.db")
	st, err := store.Open(dbPath)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	ctx := context.Background()
	if err := st.CreateProject(ctx, "default", "default", projectRoot); err != nil {
		if errx.GetKind(err) != errx.KindConflict {
			st.Close()
			return nil, err
		}
	}
	// Workspace Trust: unconfirmed fingerprint degrades to read-only and
	// suppresses project-scoped hooks/MCP/skills (Plan 04 §5).
	fingerprint, _ := config.TrustFingerprint(projectRoot)
	trusted := false
	if fingerprint != "" {
		if rec, err := st.GetTrust(ctx, "default"); err == nil && rec.Fingerprint == fingerprint {
			trusted = true
		}
	}

	// Crash recovery: in_progress -> interrupted + synthetic tool results.
	if seeds, err := st.RecoverInterrupted(ctx); err == nil {
		for _, seed := range seeds {
			vis, _ := domain.DefaultVis(seed.Kind)
			item := domain.Item{ID: string(domain.NewID()), ThreadID: seed.ThreadID, Kind: seed.Kind,
				Origin: seed.Origin, ModelRole: domain.RoleTool, Vis: vis, Status: "completed",
				Payload: seed.Payload, CreatedAt: time.Now().UTC().UnixMilli()}
			_, _ = st.AppendItem(ctx, item)
		}
	}

	// Providers
	hub := provider.NewHub()
	for id, pc := range cfg.Providers {
		pcfg := toProviderConfig(id, pc, secrets)
		p, perr := provider.New(pcfg)
		if perr != nil {
			st.Close()
			return nil, perr
		}
		var models []string
		for m := range pc.Models {
			models = append(models, m)
		}
		if len(models) == 0 {
			models = []string{"default"}
		}
		hub.Add(id, p, models)
	}
	if len(cfg.Providers) == 0 {
		if !registerEnvProvider(hub, secrets) {
			hub.Add("fake", &provider.FakeProvider{Text: "fake provider: configure providers in ~/.nekomata/config.toml or run `nekomata init`"}, []string{"fake-1"})
		}
	}

	// Pricing (Plan 08 §5): $NEKOMATA_HOME/pricing.toml is optional; a
	// missing file leaves every model unpriced (cost 0), a malformed file
	// fails startup like any other config error.
	pricer := provider.NewPricer()
	if raw, err := os.ReadFile(filepath.Join(home, "pricing.toml")); err == nil {
		if err := pricer.LoadTOML(string(raw)); err != nil {
			st.Close()
			return nil, fmt.Errorf("pricing.toml: %w", err)
		}
	} else if !os.IsNotExist(err) {
		st.Close()
		return nil, fmt.Errorf("pricing.toml: %w", err)
	}

	// Memory
	mem := memory.NewStoreService(st)
	mem.Enabled = cfg.Memory.Enabled
	mem.TopK = cfg.Memory.TopK
	mem.InjectBudgetTokens = cfg.Memory.InjectBudgetTokens
	mem.ArchivedAfterDays = cfg.Memory.ArchivedAfterDays
	mem.MinUseCount = cfg.Memory.MinUseCount
	if len(cfg.Memory.Scopes) > 0 {
		scopes := map[memory.Scope]memory.ScopeCfg{}
		for name, sc := range cfg.Memory.Scopes {
			scopes[memory.Scope(name)] = memory.ScopeCfg{Read: sc.Read, WriteMode: sc.WriteMode}
		}
		mem.Scopes = scopes
	}

	// Skills
	skillRoots := skillRootsFor(home, projectRoot, cfg)
	if !trusted {
		// Untrusted projects keep only the global skill catalog.
		var globalOnly []skill.Root
		for _, r := range skillRoots {
			if r.Scope == "global" {
				globalOnly = append(globalOnly, r)
			}
		}
		skillRoots = globalOnly
	}
	skills := skill.Discover(skillRoots)
	disabledSkills := map[string]bool{}
	for _, d := range cfg.Skills.Disabled {
		disabledSkills[d] = true
	}
	var entries []ctxeng.SkillEntry
	var roRoots []string
	for _, sk := range skills {
		if !sk.Broken && !disabledSkills[sk.Name] && !sk.DisableModelInvocation {
			entries = append(entries, ctxeng.SkillEntry{Name: sk.Name, Description: sk.Description, Path: sk.Path})
		}
	}
	for _, r := range skillRoots {
		roRoots = append(roRoots, r.Dir)
	}

	// Workspace + tools (opencode worktree analogue: Manager owns isolated
	// directories, default == main root; tools resolve per-turn via ctx).
	absRoot, _ := filepath.Abs(projectRoot)
	wsMgr, err := workspace.NewManager(absRoot)
	if err != nil {
		st.Close()
		return nil, fmt.Errorf("workspace: %w", err)
	}
	for _, w := range wsMgr.List() {
		_ = st.CreateProject(ctx, w.ID, w.Name, w.Path)
	}
	ws := exec.WorkspaceSession{
		Roots: []string{absRoot}, ReadOnlyRoots: roRoots,
		DenyList: defaultDenyList(home),
	}
	wsResolver := &workspace.Resolver{
		Manager: wsMgr, Home: home,
		ReadOnlyRoots: func() []string { return append([]string{}, roRoots...) },
		DenyList:      func() []string { return defaultDenyList(home) },
	}
	blobWriter := &coreBlobWriter{st: st, dir: filepath.Join(home, "data", "blobs")}
	toolAccess := memory.ToolAccess{S: mem, Scope: memory.ScopeProject, ScopeID: "default"}
	toolAccess.Threads = func(ctx context.Context, query string, limit int) ([]string, error) {
		pid := "default"
		hits, err := st.SearchItems(ctx, query, &pid, limit)
		if err != nil {
			return nil, err
		}
		out := make([]string, 0, len(hits))
		for _, h := range hits {
			out = append(out, h.Text)
		}
		return out, nil
	}
	elicitSlot := &elicitorSlot{}
	reg := tool.NewBuiltinWithOptions(wsResolver, tool.BuiltinOptions{
		Runner: exec.NewLocal(), Blob: blobWriter, Memory: toolAccess,
		Elicitor: elicitSlot, AllowPrivateNetwork: false,
	})
	// MCP
	mcpMgr := mcp.NewManager()
	for name, mc := range cfg.MCP.Servers {
		if !trusted && mc.Scope != "global" {
			continue
		}
		srv := mcp.Server{
			ID: name, Transport: mc.Transport, URL: mc.URL, Command: mc.Command,
			Args: mc.Args, Env: mc.Env, CWD: mc.CWD, Headers: mc.Headers,
			StartupTimeout: mc.StartupTimeout, ToolTimeout: mc.ToolTimeout,
			Approval: mc.Approval, Enabled: mc.Enabled, Auth: mc.Auth,
			ToolsAllow: mc.Tools.Allow, ToolsDeny: mc.Tools.Deny,
			OAuth: mcp.OAuthConfig{
				ClientID: mc.OAuth.ClientID, Scopes: mc.OAuth.Scopes,
				DeviceAuthURL: mc.OAuth.DeviceURL, TokenURL: mc.OAuth.TokenURL,
				AuthURL: mc.OAuth.AuthURL,
			},
		}
		mcpMgr.Add(srv, nil)
	}
	_ = mcpMgr.StartAll(ctx)
	// Lazy OAuth auto-refresh (no background goroutines): the manager calls
	// back here when a tracked token is past (skew-adjusted) expiry.
	mcpMgr.RefreshFunc = func(ctx context.Context, server string, cfg mcp.OAuthConfig) (mcp.Token, error) {
		refresh, ok := secrets.Mem["mcp:"+server+":refresh"]
		if !ok || refresh == "" {
			return mcp.Token{}, fmt.Errorf("oauth: no stored refresh token for %s", server)
		}
		return mcp.RefreshToken(ctx, nil, cfg, refresh)
	}
	// OAuth session rehydration: file/env-provisioned tokens are wired
	// (headers + expiry tracking) so lazy auto-refresh works from boot
	// without an interactive flow.
	rehydrateOAuthTokens(mcpMgr, secrets)
	for _, t := range mcpMgr.Tools() {
		wire := t.Wire
		_ = reg.Register(tool.Tool{
			Name: wire, Description: t.Description, OpenWorld: true,
			NeedsApproval: t.NeedsApproval, MCPServer: t.Server, MCPTool: t.Real,
		}, func(ctx context.Context, c tool.Call) (tool.Result, error) {
			out, err := mcpMgr.Call(ctx, c.Name, c.ArgsJSON)
			if err != nil {
				return tool.Result{CallID: c.CallID, Name: c.Name, OK: false, Error: err.Error()}, nil
			}
			return tool.Result{CallID: c.CallID, Name: c.Name, OK: true, Text: out}, nil
		})
	}

	// Agent-side MCP resource/prompt consumption (Plan 09 §4): the directory
	// is exposed as read-only model tools; empty directories register nothing.
	_ = agent.RegisterMCPResourceTools(reg, mcpMgr)

	// Hooks
	hooks := hook.NewEngine()
	hooks.Workdir = absRoot
	hook.RegisterBuiltin("secret_scan", func(ctx context.Context, event string, p map[string]any) (hook.Decision, error) {
		content, _ := p["content"].(string)
		if args, ok := p["args"].(string); ok && content == "" {
			content = args
		}
		if secretLike.MatchString(content) {
			return hook.Decision{Decision: "deny", Reason: "secret detected"}, nil
		}
		return hook.Decision{Decision: "allow"}, nil
	})
	var hookList []hook.Hook
	for _, hc := range cfg.Hooks {
		if !trusted && hc.Scope != "global" {
			continue
		}
		h := hook.Hook{
			Name: hc.Name, Event: hc.Event, Type: hc.Type, Command: hc.Command,
			URL: hc.URL, Builtin: hc.Builtin, OnError: hc.OnError, Scope: hc.Scope,
			Enabled: hc.IsEnabled(),
			Matcher: hook.Matcher{Tool: hc.Matcher.Tool, Path: hc.Matcher.Path, MCPServer: hc.Matcher.MCPServer},
		}
		if h.Type == "" {
			h.Type = "command"
		}
		if hc.Timeout != "" {
			if d, err := time.ParseDuration(hc.Timeout); err == nil {
				h.Timeout = d
			}
		}
		hooks.Register(h)
		hookList = append(hookList, h)
	}
	// Secret scanning is enabled by default (Plan 11 §5); it can be turned off
	// by adding an explicit disabled hook of the same name in config.
	secretHook := hook.Hook{Name: "secret_scan", Event: "memory_write", Type: "builtin",
		Builtin: "secret_scan", Enabled: true, Scope: "global"}
	hooks.Register(secretHook)
	hookList = append(hookList, secretHook)
	toolSecretHook := hook.Hook{Name: "secret_scan_tool", Event: "pre_tool_use", Type: "builtin",
		Builtin: "secret_scan", Enabled: true, Scope: "global"}
	hooks.Register(toolSecretHook)
	hookList = append(hookList, toolSecretHook)

	mem.PreWrite = func(ctx context.Context, scope memory.Scope, scopeID, kind, content string) error {
		if hooks == nil {
			return nil
		}
		_, _, dec := hooks.Run(ctx, "memory_write", map[string]any{
			"scope": string(scope), "scope_id": scopeID, "kind": kind, "content": content,
		})
		if dec.Decision == "deny" {
			return fmt.Errorf("memory_write denied by hook: %s", dec.Reason)
		}
		return nil
	}

	// Context engine
	eng := ctxeng.New(st)
	eng.SetSkills(entries)
	cOpts := ctxeng.CompactOptions{
		WindowTokens: cfg.Context.WindowTokens, Threshold: cfg.Context.CompactThreshold,
		ReserveOutput: cfg.Context.ReserveOutput, KeepTurns: cfg.Context.KeepTurns,
		KeepFracMax: cfg.Context.KeepFracMax, L1ArchiveBytes: cfg.Context.L1ArchiveBytes,
		Timeout: compactionTimeout(cfg.Context.CompactionTimeout),
	}
	if sum := makeSummarizer(hub, cfg); sum != nil {
		cOpts.SummarizerWithCandidates = sum
		cOpts.CandidateSink = func(threadID string, cands []ctxeng.MemoryCandidate) {
			for _, c := range cands {
				scope := memory.Scope(c.Scope)
				scopeID := "default"
				switch scope {
				case memory.ScopeGlobal:
					scopeID = ""
				case memory.ScopeSession:
					scopeID = threadID
				}
				_, _ = mem.WriteContext(context.Background(), scope, scopeID, c.Kind, c.Content)
			}
		}
	}
	eng.SetCompactOptions(cOpts)

	rt := agent.New(st, eng, hub, reg)
	rt.Pricer = pricer
	capability := sandbox.Probe()
	sandboxState, _ := sandbox.Downgrade(cfg.Sandbox.Mode, capability)
	effectivePerm, _ := sandbox.EffectivePerm(cfg.Permissions.Mode, capability)
	rt.PermMode = effectivePerm
	if !trusted {
		// Untrusted workspace: read-only is stricter than any configured mode.
		rt.PermMode = "readonly"
	}
	rt.PermRules = []perm.Rule{{Allow: cfg.Permissions.Allow, Ask: cfg.Permissions.Ask, Deny: cfg.Permissions.Deny}}
	rt.Hooks = hooks
	rt.Memory = mem
	rt.WorkspaceRoot = absRoot
	rt.WorkspaceLookup = wsMgr.PathForOrDefault
	rt.SandboxMode = sandboxState.Mode
	for _, r := range skillRoots {
		rt.SkillRoots = append(rt.SkillRoots, r.Dir)
	}
	rt.MaxSteps = 32
	rt.AutoTitle = true
	rt.Inspector = obs.NewInspector(cfg.Privacy.RetainRequests, time.Duration(cfg.Privacy.TTLDays)*24*time.Hour)
	// Baseline context files (pi-style): AGENTS.md/CLAUDE.md project
	// instructions ride every model request via BuildOpts.ProjectContext.
	rt.ProjectContext = agent.LoadProjectContext(home, absRoot)

	svc := agent.NewService(rt)
	svc.Cfg = cfgSvc
	svc.Secrets = secrets
	svc.Memory = mem
	svc.MCP = mcpMgr
	svc.Skills = skills
	svc.Hooks = hooks
	svc.HooksCfg = hookList
	svc.Workspace = ws
	svc.WsManager = wsMgr
	// Per-workspace trust: untrusted workspaces stay read-only for their own
	// turns without forcing the whole Core read-only.
	rt.TrustedLookup = svc.IsTrusted
	svc.BlobDir = filepath.Join(home, "data", "blobs")
	svc.ProjectID = "default"
	svc.ProjectRoot = absRoot
	svc.Home = home
	svc.Fingerprint = fingerprint
	svc.Trusted = trusted
	svc.ConfiguredPermMode = cfg.Permissions.Mode

	return &coreBuild{
		St: st, Eng: eng, Rt: rt, Svc: svc, Cfg: cfgSvc, Secrets: secrets,
		MCP: mcpMgr, Mem: mem, Skills: skills, Hooks: hookList,
		ProjectRoot: absRoot, Home: home, SkillRoots: skillRoots, Elicitor: elicitSlot,
	}, nil
}

// compactionTimeout parses context.compaction_timeout (Plan 05 §5.1,
// default 30s); malformed values fall back to the default.
func compactionTimeout(raw string) time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(raw)); err == nil && d > 0 {
		return d
	}
	return 30 * time.Second
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// rehydrateOAuthTokens wires file/env-provisioned tokens into the manager:
// live headers plus expiry tracking for lazy auto-refresh. Unknown or
// malformed entries are skipped (the interactive flow remains available).
func rehydrateOAuthTokens(mgr *mcp.Manager, secrets *config.SecretStore) {
	if mgr == nil || secrets == nil {
		return
	}
	for _, s := range mgr.Servers() {
		name, _ := s["server"].(string)
		if name == "" {
			continue
		}
		tok, ok := secrets.Get("mcp:" + name)
		if !ok || tok == "" {
			continue
		}
		_ = mgr.SetAuthHeader(name, "Bearer "+tok)
		if expStr, ok := secrets.Get("mcp:" + name + ":expires_at_ms"); ok {
			if expMs, err := strconv.ParseInt(strings.TrimSpace(expStr), 10, 64); err == nil && expMs > 0 {
				mgr.NoteTokenExpiry(name, expMs)
			}
		}
	}
}

func defaultDenyList(home string) []string {
	var out []string
	for _, d := range []string{".ssh", ".aws", ".gnupg", ".config/gcloud"} {
		out = append(out, filepath.Join(home, d))
	}
	return out
}

func skillRootsFor(home, projectRoot string, cfg config.Config) []skill.Root {
	var roots []skill.Root
	roots = append(roots, skill.Root{Scope: "global", Dir: filepath.Join(home, "skills")})
	roots = append(roots, skill.Root{Scope: "global", Dir: filepath.Join(home, ".agents", "skills")})
	roots = append(roots, skill.Root{Scope: "project", Dir: filepath.Join(projectRoot, ".nekomata", "skills")})
	roots = append(roots, skill.Root{Scope: "project", Dir: filepath.Join(projectRoot, "skills")})
	roots = append(roots, skill.Root{Scope: "project", Dir: filepath.Join(projectRoot, ".agents", "skills")})
	for _, er := range cfg.Skills.ExtraRoots {
		if !filepath.IsAbs(er) {
			er = filepath.Join(projectRoot, er)
		}
		roots = append(roots, skill.Root{Scope: "extra", Dir: er})
	}
	return roots
}

func toProviderConfig(id string, pc config.ProviderCfg, secrets *config.SecretStore) provider.Config {
	return agent.ToProviderConfig(id, pc, secrets)
}

func registerEnvProvider(hub *provider.HubImpl, secrets *config.SecretStore) bool {
	type envSpec struct {
		env     string
		id      string
		apiType string
		baseURL string
		model   string
		header  string
		scheme  string
	}
	specs := []envSpec{
		{"DEEPSEEK_API_KEY", "deepseek", "openai-chat", "https://api.deepseek.com/v1", "deepseek-chat", "Authorization", "Bearer"},
		{"OPENAI_API_KEY", "openai", "openai-chat", "https://api.openai.com/v1", "gpt-4o-mini", "Authorization", "Bearer"},
		{"ANTHROPIC_API_KEY", "anthropic", "anthropic", "https://api.anthropic.com", "claude-sonnet-4-20250514", "x-api-key", ""},
		{"GEMINI_API_KEY", "gemini", "gemini", "https://generativelanguage.googleapis.com/v1beta", "gemini-2.5-flash", "x-goog-api-key", ""},
	}
	for _, sp := range specs {
		key := strings.TrimSpace(os.Getenv(sp.env))
		if key == "" {
			continue
		}
		secrets.Mem[sp.id] = key
		pc := config.ProviderCfg{
			APIType: sp.apiType,
			BaseURL: sp.baseURL,
			Auth:    config.AuthCfg{SecretRef: "secret://" + sp.id, Header: sp.header, Scheme: sp.scheme},
		}
		p, err := provider.New(toProviderConfig(sp.id, pc, secrets))
		if err != nil {
			continue
		}
		hub.Add(sp.id, p, []string{sp.model})
		return true
	}
	return false
}

func makeSummarizer(hub provider.Hub, cfg config.Config) func(ctx context.Context, input string) (string, []string, []ctxeng.MemoryCandidate, []string, error) {
	list := hub.List()
	if len(list) == 0 {
		return nil
	}
	pid := list[0].ID
	model := ""
	if len(list[0].Models) > 0 {
		model = list[0].Models[0]
	}
	if cfg.Profiles != nil {
		if ref, ok := cfg.Profiles["compact"]; ok && ref.Provider != "" {
			pid, model = ref.Provider, ref.Model
		}
	}
	return func(ctx context.Context, input string) (string, []string, []ctxeng.MemoryCandidate, []string, error) {
		p, err := hub.Get(pid, model)
		if err != nil {
			return "", nil, nil, nil, err
		}
		req := provider.ModelRequest{
			System: "You compress conversation history for a coding agent. " +
				"Return strict JSON only, no prose: " +
				`{"summary":"...","session_notes":["..."],"memory_candidates":[{"scope":"session|project|global","kind":"fact","content":"..."}],"skills_used":["skill-a"]}` +
				" The summary must cover, in order: goal; completed work; key decisions and why; " +
				"pending work and next steps; files/commands/identifiers quoted verbatim; " +
				"constraints and user preferences; open questions. " +
				"session_notes holds operator-facing state the next turn needs (ids, paths, exact strings). " +
				"memory_candidates holds durable atomic facts (scope session for this thread, project/global sparingly). " +
				"skills_used names skills referenced in the covered range.",
			Messages: []provider.WireMsg{{Role: "user", Text: input}},
			Model:    model,
			Meta:     map[string]any{},
		}
		ch, err := p.Stream(ctx, req)
		if err != nil {
			return "", nil, nil, nil, err
		}
		var b strings.Builder
		for ev := range ch {
			switch ev.Kind {
			case "text_delta":
				b.WriteString(ev.Text)
			case "error":
				return "", nil, nil, nil, fmt.Errorf("summarizer: %s", ev.Err.Message)
			}
		}
		raw := b.String()
		var out struct {
			Summary          string                   `json:"summary"`
			SessionNotes     []string                 `json:"session_notes"`
			MemoryCandidates []ctxeng.MemoryCandidate `json:"memory_candidates"`
			SkillsUsed       []string                 `json:"skills_used"`
		}
		if json.Unmarshal([]byte(extractJSON(raw)), &out) == nil && out.Summary != "" {
			return out.Summary, out.SessionNotes, out.MemoryCandidates, out.SkillsUsed, nil
		}
		if strings.TrimSpace(raw) == "" {
			return "", nil, nil, nil, fmt.Errorf("empty summary")
		}
		return raw, nil, nil, nil, nil
	}
}

func extractJSON(s string) string {
	i := strings.Index(s, "{")
	j := strings.LastIndex(s, "}")
	if i >= 0 && j > i {
		return s[i : j+1]
	}
	return s
}

// elicitorSlot lets serve inject a UI-backed elicitor after core construction.
type elicitorSlot struct {
	mu sync.Mutex
	e  tool.Elicitor
}

func (s *elicitorSlot) Set(e tool.Elicitor) { s.mu.Lock(); s.e = e; s.mu.Unlock() }

func (s *elicitorSlot) Ask(ctx context.Context, prompt string, options []string) (string, error) {
	s.mu.Lock()
	e := s.e
	s.mu.Unlock()
	if e == nil {
		return "", fmt.Errorf("ask_user unavailable: no UI elicitor")
	}
	return e.Ask(ctx, prompt, options)
}

var secretLike = regexp.MustCompile(`(?i)(api[_-]?key|token|secret|passwd|password)\s*[:=]\s*\S+|-----BEGIN [A-Z ]*PRIVATE KEY-----`)

type coreBlobWriter struct {
	st  store.Store
	dir string
}

func (b *coreBlobWriter) Put(ctx context.Context, text string) (string, error) {
	sum := sha256.Sum256([]byte(text))
	sha := hex.EncodeToString(sum[:])
	p := filepath.Join(b.dir, sha[:2], sha[2:4], sha)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return "", err
	}
	if err := os.WriteFile(p, []byte(text), 0600); err != nil {
		return "", err
	}
	if err := b.st.UpsertBlob(ctx, sha, int64(len(text)), "text/plain"); err != nil {
		return "", err
	}
	_ = b.st.BlobRef(ctx, sha, 1)
	return sha, nil
}
