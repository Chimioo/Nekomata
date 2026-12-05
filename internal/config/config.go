package config

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"nekomata/internal/errx"
)

// Config is the merged configuration view (Plan 04 §3). TOML keys are
// snake_case; NMP config/read returns the same shape as JSON.
type Config struct {
	Version      int                    `json:"version" toml:"version"`
	Providers    map[string]ProviderCfg `json:"providers" toml:"providers"`
	Profiles     map[string]ProfileRef  `json:"profiles" toml:"profiles"`
	RecentModels []ProfileRef           `json:"recent_models,omitempty" toml:"recent_models"`
	MCP          MCPGlobal              `json:"mcp" toml:"mcp"`
	Skills      SkillCfg               `json:"skills" toml:"skills"`
	Hooks       []HookCfg              `json:"hooks" toml:"hooks"`
	Memory      MemoryCfg              `json:"memory" toml:"memory"`
	Permissions PermCfg                `json:"permissions" toml:"permissions"`
	Sandbox     SandboxCfg             `json:"sandbox" toml:"sandbox"`
	Context     ContextCfg             `json:"context" toml:"context"`
	Server      ServerCfg              `json:"server" toml:"server"`
	Privacy     PrivacyCfg             `json:"privacy" toml:"privacy"`
}

type ProviderCfg struct {
	DisplayName     string                   `json:"display_name" toml:"display_name"`
	Remark          string                   `json:"remark" toml:"remark"`
	Homepage        string                   `json:"homepage" toml:"homepage"`
	APIType        string                   `json:"api_type" toml:"api_type"`
	BaseURL        string                   `json:"base_url" toml:"base_url"`
	FullURL        bool                     `json:"full_url" toml:"full_url"`
	UserAgent      string                   `json:"user_agent" toml:"user_agent"`
	Auth           AuthCfg                  `json:"auth" toml:"auth"`
	Headers        map[string]string        `json:"headers" toml:"headers"`
	Query          map[string]string        `json:"query" toml:"query"`
	BodyMerge      map[string]any           `json:"body_merge" toml:"body_merge"`
	BodyOps        []JSONPatchOp            `json:"body_ops" toml:"body_ops"`
	Compat         CompatCfg                `json:"compat" toml:"compat"`
	Caps           *ModelCaps               `json:"caps,omitempty" toml:"caps"`
	Network        NetCfg                   `json:"network" toml:"network"`
	Models         map[string]ModelOverride `json:"models" toml:"models"`
	UnsafeOverride bool                     `json:"unsafe_override" toml:"unsafe_override"`
}

type AuthCfg struct {
	SecretRef string `json:"secret_ref" toml:"secret_ref"`
	Header    string `json:"header" toml:"header"`
	Scheme    string `json:"scheme" toml:"scheme"`
}

// JSONPatchOp is one RFC6902 operation for body_ops.
type JSONPatchOp struct {
	Op    string `json:"op" toml:"op"`
	Path  string `json:"path" toml:"path"`
	Value any    `json:"value,omitempty" toml:"value"`
	From  string `json:"from,omitempty" toml:"from"`
}

type CompatCfg struct {
	MaxTokensField        string `json:"max_tokens_field" toml:"max_tokens_field"`
	SupportsDeveloperRole bool   `json:"supports_developer_role" toml:"supports_developer_role"`
	ToolChoice            bool   `json:"tool_choice" toml:"tool_choice"`
	MergeConsecutiveUser  bool   `json:"merge_consecutive_user" toml:"merge_consecutive_user"`
	SystemAsUser          bool   `json:"system_as_user" toml:"system_as_user"`
	ReasoningField        string `json:"reasoning_field" toml:"reasoning_field"`
	ParallelToolCalls     bool   `json:"parallel_tool_calls" toml:"parallel_tool_calls"`
	StripUnknownParams    bool   `json:"strip_unknown_params" toml:"strip_unknown_params"`
	StrictAlternation     bool   `json:"strict_alternation" toml:"strict_alternation"`
}

type ModelCaps struct {
	Context           int  `json:"context" toml:"context"`
	MaxOutput         int  `json:"max_output" toml:"max_output"`
	Vision            bool `json:"vision" toml:"vision"`
	ToolUse           bool `json:"tool_use" toml:"tool_use"`
	Reasoning         bool `json:"reasoning" toml:"reasoning"`
	Cache             bool `json:"cache" toml:"cache"`
	StrictAlternation bool `json:"strict_alternation" toml:"strict_alternation"`
}

type NetCfg struct {
	Proxy               string   `json:"proxy" toml:"proxy"`
	ConnectTimeoutMs    int      `json:"connect_timeout_ms" toml:"connect_timeout_ms"`
	FirstTokenTimeoutMs int      `json:"first_token_timeout_ms" toml:"first_token_timeout_ms"`
	TotalTimeoutMs      int      `json:"total_timeout_ms" toml:"total_timeout_ms"`
	TLSInsecure         bool     `json:"tls_insecure" toml:"tls_insecure"`
	RetryMax            int      `json:"retry_max" toml:"retry_max"`
	Fallback            []string `json:"fallback" toml:"fallback"`
}

type ModelOverride struct {
	DisplayName          string `json:"display_name" toml:"display_name"`
	ReasoningLevel       string `json:"reasoning_level" toml:"reasoning_level"`
	Context           int   `json:"context" toml:"context"`
	MaxOutput         int   `json:"max_output" toml:"max_output"`
	Vision            *bool `json:"vision,omitempty" toml:"vision"`
	Reasoning         *bool `json:"reasoning,omitempty" toml:"reasoning"`
	Cache             *bool `json:"cache,omitempty" toml:"cache"`
	StrictAlternation *bool `json:"strict_alternation,omitempty" toml:"strict_alternation"`
}

type ProfileRef struct {
	Provider string `json:"provider" toml:"provider"`
	Model    string `json:"model" toml:"model"`
}

type MCPGlobal struct {
	Servers map[string]MCPServer `json:"servers" toml:"servers"`
}

type MCPServer struct {
	Transport      string            `json:"transport" toml:"transport"`
	URL            string            `json:"url" toml:"url"`
	Command        string            `json:"command" toml:"command"`
	Args           []string          `json:"args" toml:"args"`
	Env            []string          `json:"env" toml:"env"`
	CWD            string            `json:"cwd" toml:"cwd"`
	Headers        map[string]string `json:"headers" toml:"headers"`
	Enabled        bool              `json:"enabled" toml:"enabled"`
	Eager          bool              `json:"eager" toml:"eager"`
	StartupTimeout string            `json:"startup_timeout" toml:"startup_timeout"`
	ToolTimeout    string            `json:"tool_timeout" toml:"tool_timeout"`
	Tools          MCPTools          `json:"tools" toml:"tools"`
	Approval       string            `json:"approval" toml:"approval"` // ask|always_allow
	Auth           string            `json:"auth" toml:"auth"`         // none|bearer|oauth
	OAuth          MCPOAuth          `json:"oauth" toml:"oauth"`
	RunOn          string            `json:"run_on" toml:"run_on"`     // core|executor:ID
	Scope          string            `json:"scope" toml:"scope"`       // global|project
}

// MCPOAuth is the IdP wiring for auth == "oauth" (Plan 09 §6).
type MCPOAuth struct {
	ClientID  string   `json:"client_id" toml:"client_id"`
	DeviceURL string   `json:"device_url" toml:"device_url"`
	TokenURL  string   `json:"token_url" toml:"token_url"`
	AuthURL   string   `json:"auth_url" toml:"auth_url"`
	Scopes    []string `json:"scopes" toml:"scopes"`
}

type MCPTools struct {
	Allow []string `json:"allow" toml:"allow"`
	Deny  []string `json:"deny" toml:"deny"`
}

type SkillCfg struct {
	ExtraRoots        []string `json:"extra_roots" toml:"extra_roots"`
	HotReload         bool     `json:"hot_reload" toml:"hot_reload"`
	MaxCatalogEntries int      `json:"max_catalog_entries" toml:"max_catalog_entries"`
	Disabled          []string `json:"disabled" toml:"disabled"`
}

type HookCfg struct {
	Name    string      `json:"name" toml:"name"`
	Event   string      `json:"event" toml:"event"`
	Matcher HookMatcher `json:"matcher" toml:"matcher"`
	Type    string      `json:"type" toml:"type"` // command|http|builtin
	Command string      `json:"command" toml:"command"`
	URL     string      `json:"url" toml:"url"`
	Builtin string      `json:"builtin" toml:"builtin"`
	Timeout string      `json:"timeout" toml:"timeout"`
	OnError string      `json:"on_error" toml:"on_error"` // fail_open|fail_closed
	Enabled *bool       `json:"enabled,omitempty" toml:"enabled"`
	Scope   string      `json:"scope" toml:"scope"` // global|project|session
}

func (h HookCfg) IsEnabled() bool { return h.Enabled == nil || *h.Enabled }

type HookMatcher struct {
	Tool      string `json:"tool" toml:"tool"`
	Path      string `json:"path" toml:"path"`
	MCPServer string `json:"mcp_server" toml:"mcp_server"`
}

type MemoryCfg struct {
	Enabled            bool                      `json:"enabled" toml:"enabled"`
	Scopes             map[string]MemoryScopeCfg `json:"scopes" toml:"scopes"`
	InjectBudgetTokens int                       `json:"inject_budget_tokens" toml:"inject_budget_tokens"`
	TopK               int                       `json:"top_k" toml:"top_k"`
	ArchivedAfterDays  int                       `json:"archived_after_days" toml:"archived_after_days"`
	MinUseCount        int                       `json:"min_use_count" toml:"min_use_count"`
}

type MemoryScopeCfg struct {
	Read      bool   `json:"read" toml:"read"`
	WriteMode string `json:"write_mode" toml:"write_mode"` // auto|review|off
}

type PermCfg struct {
	Mode            string   `json:"mode" toml:"mode"`
	Unattended      string   `json:"unattended" toml:"unattended"`
	ApprovalTimeout string   `json:"approval_timeout" toml:"approval_timeout"`
	Allow           []string `json:"allow" toml:"allow"`
	Ask             []string `json:"ask" toml:"ask"`
	Deny            []string `json:"deny" toml:"deny"`
}

type SandboxCfg struct {
	Mode     string   `json:"mode" toml:"mode"`
	Net      string   `json:"net" toml:"net"` // deny|allow
	AllowNet []string `json:"allow_net" toml:"allow_net"`
}

type ContextCfg struct {
	CompactThreshold   float64 `json:"compact_threshold" toml:"compact_threshold"`
	ReserveOutput      int     `json:"reserve_output" toml:"reserve_output"`
	KeepTurns          int     `json:"keep_turns" toml:"keep_turns"`
	KeepFracMax        float64 `json:"keep_frac_max" toml:"keep_frac_max"`
	L1ArchiveBytes     int     `json:"l1_archive_bytes" toml:"l1_archive_bytes"`
	WindowTokens       int     `json:"window_tokens" toml:"window_tokens"`
	CompactionModel    string  `json:"compaction_model" toml:"compaction_model"`
	CompactionTimeout  string  `json:"compaction_timeout" toml:"compaction_timeout"`
	TemplateVer        int     `json:"template_ver" toml:"template_ver"`
	SystemPrefixBudget int     `json:"system_prefix_budget_tokens" toml:"system_prefix_budget_tokens"`
	CacheTailN         int     `json:"cache_tail_n" toml:"cache_tail_n"`
}

type ServerCfg struct {
	Listen  string `json:"listen" toml:"listen"`
	UDSPath string `json:"uds_path" toml:"uds_path"`
	TLS     bool   `json:"tls" toml:"tls"`
	TLSCert string `json:"tls_cert" toml:"tls_cert"`
	TLSKey  string `json:"tls_key" toml:"tls_key"`
	Relay   string `json:"relay" toml:"relay"`
	RelayID string `json:"relay_id" toml:"relay_id"`
}

type PrivacyCfg struct {
	RetainRequests int  `json:"retain_requests" toml:"retain_requests"`
	TTLDays        int  `json:"ttl_days" toml:"ttl_days"`
	InspectEnabled bool `json:"inspect_enabled" toml:"inspect_enabled"`
}

func Defaults() Config {
	return Config{
		Version:   1,
		Providers: map[string]ProviderCfg{},
		Profiles:  map[string]ProfileRef{},
		MCP:       MCPGlobal{Servers: map[string]MCPServer{}},
		Skills:    SkillCfg{HotReload: true, MaxCatalogEntries: 50},
		Memory: MemoryCfg{
			Enabled: true,
			Scopes: map[string]MemoryScopeCfg{
				"session": {Read: true, WriteMode: "auto"},
				"project": {Read: true, WriteMode: "auto"},
				"global":  {Read: true, WriteMode: "review"},
			},
			InjectBudgetTokens: 1500,
			TopK:               5,
			ArchivedAfterDays:  90,
		},
		Permissions: PermCfg{Mode: "ask", Unattended: "wait", ApprovalTimeout: "5m"},
		Sandbox:     SandboxCfg{Mode: "workspace-write", Net: "deny"},
		Context: ContextCfg{
			CompactThreshold: 0.8, ReserveOutput: 4096, KeepTurns: 1, KeepFracMax: 0.2,
			L1ArchiveBytes: 8192, WindowTokens: 128000, CompactionModel: "cheap",
			CompactionTimeout: "30s", TemplateVer: 1, SystemPrefixBudget: 8000, CacheTailN: 2,
		},
		Server:  ServerCfg{Listen: "127.0.0.1:7788"},
		Privacy: PrivacyCfg{RetainRequests: 20, TTLDays: 7, InspectEnabled: true},
	}
}

// LoadFile loads one TOML layer on top of defaults.
func LoadFile(path string) (Config, error) {
	cfg := Defaults()
	if path == "" {
		return cfg, nil
	}
	m, err := readTOMLFile(path)
	if err != nil {
		return cfg, err
	}
	if m == nil {
		return cfg, nil
	}
	if err := applyMap(m, &cfg); err != nil {
		return cfg, errx.Wrap(errx.KindInvalidConfig, fmt.Sprintf("bad config %s: %v", path, err), err)
	}
	normalize(&cfg)
	if err := Validate(cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// LoadLayers applies default < global < project in order. Missing files are
// skipped; malformed files return a locatable invalid_config error.
func LoadLayers(globalPath, projectPath string) (Config, error) {
	cfg := Defaults()
	for _, p := range []string{globalPath, projectPath} {
		if p == "" {
			continue
		}
		m, err := readTOMLFile(p)
		if err != nil {
			return cfg, err
		}
		if m == nil {
			continue
		}
		if err := applyMap(m, &cfg); err != nil {
			return cfg, errx.Wrap(errx.KindInvalidConfig, fmt.Sprintf("bad config %s: %v", p, err), err)
		}
	}
	normalize(&cfg)
	if err := Validate(cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func readTOMLFile(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, errx.Wrap(errx.KindInternal, "read config", err)
	}
	m, err := decodeTOML(string(data))
	if err != nil {
		return nil, errx.Wrap(errx.KindInvalidConfig, fmt.Sprintf("bad TOML %s: %v", path, err), err)
	}
	return m, nil
}

// ApplyOverrides applies session/turn JSON override maps on top of base.
// Overrides may only tighten permissions: allow entries in a higher layer are
// ignored when trust has not granted them (enforced by Service/MergePermissions).
func ApplyOverrides(base Config, overrides map[string]any) (Config, error) {
	if len(overrides) == 0 {
		return base, nil
	}
	out := base
	if err := applyMap(overrides, &out); err != nil {
		return base, errx.Wrap(errx.KindInvalidConfig, "bad overrides: "+err.Error(), err)
	}
	normalize(&out)
	if err := Validate(out); err != nil {
		return base, err
	}
	return out, nil
}

// Merge overlays a later layer on an earlier one. Maps deep-merge, lists
// replace unless explicitly appended; permission lists append across layers.
func Merge(base, overlay Config) Config {
	out := base
	mergeProviders(&out, overlay)
	for k, v := range overlay.Profiles {
		if out.Profiles == nil {
			out.Profiles = map[string]ProfileRef{}
		}
		out.Profiles[k] = v
	}
	if len(overlay.RecentModels) > 0 {
		out.RecentModels = append([]ProfileRef(nil), overlay.RecentModels...)
	}
	for k, v := range overlay.MCP.Servers {
		if out.MCP.Servers == nil {
			out.MCP.Servers = map[string]MCPServer{}
		}
		cur := out.MCP.Servers[k]
		out.MCP.Servers[k] = mergeMCPServer(cur, v)
	}
	if len(overlay.Skills.ExtraRoots) > 0 {
		out.Skills.ExtraRoots = overlay.Skills.ExtraRoots
	}
	if len(overlay.Hooks) > 0 {
		out.Hooks = append(out.Hooks, overlay.Hooks...)
	}
	if overlay.Memory.Enabled {
		out.Memory.Enabled = true
	}
	if len(overlay.Memory.Scopes) > 0 {
		if out.Memory.Scopes == nil {
			out.Memory.Scopes = map[string]MemoryScopeCfg{}
		}
		for k, v := range overlay.Memory.Scopes {
			cur := out.Memory.Scopes[k]
			if v.WriteMode != "" {
				cur.WriteMode = v.WriteMode
				cur.Read = true
			}
			if v.Read {
				cur.Read = true
			}
			out.Memory.Scopes[k] = cur
		}
	}
	if overlay.Memory.TopK != 0 {
		out.Memory.TopK = overlay.Memory.TopK
	}
	if overlay.Memory.InjectBudgetTokens != 0 {
		out.Memory.InjectBudgetTokens = overlay.Memory.InjectBudgetTokens
	}
	if overlay.Permissions.Mode != "" {
		out.Permissions.Mode = overlay.Permissions.Mode
	}
	if overlay.Permissions.Unattended != "" {
		out.Permissions.Unattended = overlay.Permissions.Unattended
	}
	out.Permissions.Allow = append(append([]string{}, out.Permissions.Allow...), overlay.Permissions.Allow...)
	out.Permissions.Ask = append(append([]string{}, out.Permissions.Ask...), overlay.Permissions.Ask...)
	out.Permissions.Deny = append(append([]string{}, out.Permissions.Deny...), overlay.Permissions.Deny...)
	if overlay.Sandbox.Mode != "" {
		out.Sandbox = overlay.Sandbox
	}
	if overlay.Context.TemplateVer != 0 {
		out.Context = overlay.Context
	}
	if overlay.Server.Listen != "" {
		out.Server = overlay.Server
	}
	if overlay.Privacy.RetainRequests != 0 {
		out.Privacy = overlay.Privacy
	}
	normalize(&out)
	return out
}

func mergeProviders(out *Config, overlay Config) {
	if len(overlay.Providers) == 0 {
		return
	}
	if out.Providers == nil {
		out.Providers = map[string]ProviderCfg{}
	}
	for k, v := range overlay.Providers {
		cur := out.Providers[k]
		if v.APIType != "" {
			cur.APIType = v.APIType
		}
		if v.BaseURL != "" {
			cur.BaseURL = v.BaseURL
		}
		if v.Auth.SecretRef != "" || v.Auth.Header != "" || v.Auth.Scheme != "" {
			cur.Auth = v.Auth
		}
		cur.Headers = mergeStringMap(cur.Headers, v.Headers)
		cur.Query = mergeStringMap(cur.Query, v.Query)
		cur.BodyMerge = mergeAnyMap(cur.BodyMerge, v.BodyMerge)
		if len(v.BodyOps) > 0 {
			cur.BodyOps = v.BodyOps
		}
		if v.Compat != (CompatCfg{}) {
			cur.Compat = v.Compat
		}
		if v.Caps != nil {
			cur.Caps = v.Caps
		}
		if !netEmpty(v.Network) {
			cur.Network = v.Network
		}
		if len(v.Models) > 0 {
			if cur.Models == nil {
				cur.Models = map[string]ModelOverride{}
			}
			for mk, mv := range v.Models {
				cur.Models[mk] = mv
			}
		}
		if v.UnsafeOverride {
			cur.UnsafeOverride = true
		}
		out.Providers[k] = cur
	}
}

func netEmpty(n NetCfg) bool {
	return n.Proxy == "" && n.ConnectTimeoutMs == 0 && n.FirstTokenTimeoutMs == 0 &&
		n.TotalTimeoutMs == 0 && !n.TLSInsecure && n.RetryMax == 0 && len(n.Fallback) == 0
}

func mergeMCPServer(a, b MCPServer) MCPServer {
	out := a
	if b.Transport != "" {
		out.Transport = b.Transport
	}
	if b.URL != "" {
		out.URL = b.URL
	}
	if b.Command != "" {
		out.Command = b.Command
	}
	if b.Args != nil {
		out.Args = b.Args
	}
	if b.Env != nil {
		out.Env = b.Env
	}
	if b.CWD != "" {
		out.CWD = b.CWD
	}
	out.Headers = mergeStringMap(out.Headers, b.Headers)
	if b.Enabled {
		out.Enabled = true
	}
	if b.Eager {
		out.Eager = true
	}
	if b.StartupTimeout != "" {
		out.StartupTimeout = b.StartupTimeout
	}
	if b.ToolTimeout != "" {
		out.ToolTimeout = b.ToolTimeout
	}
	if b.Tools.Allow != nil {
		out.Tools.Allow = b.Tools.Allow
	}
	if b.Tools.Deny != nil {
		out.Tools.Deny = b.Tools.Deny
	}
	if b.Approval != "" {
		out.Approval = b.Approval
	}
	if b.Auth != "" {
		out.Auth = b.Auth
	}
	if b.OAuth.ClientID != "" {
		out.OAuth.ClientID = b.OAuth.ClientID
	}
	if b.OAuth.DeviceURL != "" {
		out.OAuth.DeviceURL = b.OAuth.DeviceURL
	}
	if b.OAuth.TokenURL != "" {
		out.OAuth.TokenURL = b.OAuth.TokenURL
	}
	if b.OAuth.AuthURL != "" {
		out.OAuth.AuthURL = b.OAuth.AuthURL
	}
	if b.OAuth.Scopes != nil {
		out.OAuth.Scopes = b.OAuth.Scopes
	}
	if b.RunOn != "" {
		out.RunOn = b.RunOn
	}
	if b.Scope != "" {
		out.Scope = b.Scope
	}
	return out
}

func mergeStringMap(a, b map[string]string) map[string]string {
	if b == nil {
		return a
	}
	out := map[string]string{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

func mergeAnyMap(a, b map[string]any) map[string]any {
	if b == nil {
		return a
	}
	out := map[string]any{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		if bm, ok := out[k].(map[string]any); ok {
			if pm, ok2 := v.(map[string]any); ok2 {
				out[k] = mergeAnyMap(bm, pm)
				continue
			}
		}
		out[k] = v
	}
	return out
}

func normalize(c *Config) {
	if c.Providers == nil {
		c.Providers = map[string]ProviderCfg{}
	}
	if c.Profiles == nil {
		c.Profiles = map[string]ProfileRef{}
	}
	if c.MCP.Servers == nil {
		c.MCP.Servers = map[string]MCPServer{}
	}
	if c.Memory.Scopes == nil {
		c.Memory.Scopes = map[string]MemoryScopeCfg{}
	}
	for name, sc := range c.Memory.Scopes {
		if !sc.Read && sc.WriteMode == "" {
			continue
		}
		if sc.WriteMode == "off" {
			sc.Read = false
		}
		c.Memory.Scopes[name] = sc
	}
	for name, p := range c.Providers {
		if p.Headers == nil {
			p.Headers = map[string]string{}
		}
		if p.Query == nil {
			p.Query = map[string]string{}
		}
		if p.Models == nil {
			p.Models = map[string]ModelOverride{}
		}
		c.Providers[name] = p
	}
	if c.Sandbox.Net == "" {
		c.Sandbox.Net = "deny"
	}
}

var protectedBodyFields = []string{"messages", "input", "tools", "stream", "model"}

func Validate(c Config) error {
	for name, p := range c.Providers {
		for _, f := range protectedBodyFields {
			if _, ok := p.BodyMerge[f]; ok && !p.UnsafeOverride {
				return errx.InvalidConfig(fmt.Sprintf("provider %s: body_merge.%s requires unsafe_override", name, f))
			}
		}
		for hk := range p.Headers {
			if !validHeaderName(hk) {
				return errx.InvalidConfig("bad header name: " + hk)
			}
		}
		for i, op := range p.BodyOps {
			switch op.Op {
			case "add", "remove", "replace", "move", "copy", "test":
			default:
				return errx.InvalidConfig(fmt.Sprintf("provider %s: body_ops[%d] invalid op %q", name, i, op.Op))
			}
			if op.Path == "" {
				return errx.InvalidConfig(fmt.Sprintf("provider %s: body_ops[%d] path required", name, i))
			}
			for _, f := range protectedBodyFields {
				if strings.TrimPrefix(op.Path, "/") == f && !p.UnsafeOverride {
					return errx.InvalidConfig(fmt.Sprintf("provider %s: body_ops.%s requires unsafe_override", name, f))
				}
			}
		}
	}
	for i, h := range c.Hooks {
		switch h.Type {
		case "", "command":
			if h.Command == "" {
				return errx.InvalidConfig(fmt.Sprintf("hooks[%d]: command required", i))
			}
		case "http":
			if h.URL == "" {
				return errx.InvalidConfig(fmt.Sprintf("hooks[%d]: url required", i))
			}
		case "builtin":
			if h.Builtin == "" {
				return errx.InvalidConfig(fmt.Sprintf("hooks[%d]: builtin required", i))
			}
		default:
			return errx.InvalidConfig(fmt.Sprintf("hooks[%d]: invalid type %q", i, h.Type))
		}
		if h.OnError != "" && h.OnError != "fail_open" && h.OnError != "fail_closed" {
			return errx.InvalidConfig(fmt.Sprintf("hooks[%d]: on_error %q", i, h.OnError))
		}
		if h.Timeout != "" {
			if _, err := time.ParseDuration(h.Timeout); err != nil {
				return errx.InvalidConfig(fmt.Sprintf("hooks[%d]: bad timeout", i))
			}
		}
		switch h.Event {
		case "", "session_start", "session_end", "user_prompt_submit", "pre_model_request",
			"post_model_response", "pre_tool_use", "post_tool_use", "post_tool_failure",
			"permission_request", "pre_compact", "post_compact", "turn_stop", "notification",
			"subagent_start", "subagent_stop", "memory_write":
		default:
			return errx.InvalidConfig(fmt.Sprintf("hooks[%d]: unknown event %q", i, h.Event))
		}
	}
	for name, m := range c.MCP.Servers {
		if (m.URL == "") == (m.Command == "") {
			return errx.InvalidConfig(fmt.Sprintf("mcp %s: exactly one of url/command required", name))
		}
		if m.Transport != "" && m.Transport != "stdio" && m.Transport != "http" && m.Transport != "sse" {
			return errx.InvalidConfig(fmt.Sprintf("mcp %s: invalid transport %q", name, m.Transport))
		}
		if m.Approval != "" && m.Approval != "ask" && m.Approval != "always_allow" {
			return errx.InvalidConfig(fmt.Sprintf("mcp %s: invalid approval %q", name, m.Approval))
		}
		switch m.Auth {
		case "", "none", "bearer", "oauth":
		default:
			return errx.InvalidConfig(fmt.Sprintf("mcp %s: invalid auth %q", name, m.Auth))
		}
		if m.Auth == "oauth" {
			if m.Transport == "stdio" {
				return errx.InvalidConfig(fmt.Sprintf("mcp %s: oauth requires http transport", name))
			}
			if m.OAuth.ClientID == "" || m.OAuth.TokenURL == "" {
				return errx.InvalidConfig(fmt.Sprintf("mcp %s: oauth requires oauth.client_id and oauth.token_url", name))
			}
		}
	}
	if c.Memory.TopK < 0 || c.Memory.TopK > 20 {
		return errx.InvalidConfig("memory.top_k must be 0..20")
	}
	for name, sc := range c.Memory.Scopes {
		switch sc.WriteMode {
		case "", "auto", "review", "off":
		default:
			return errx.InvalidConfig(fmt.Sprintf("memory.scopes.%s.write_mode invalid: %s", name, sc.WriteMode))
		}
		if name != "session" && name != "project" && name != "global" {
			return errx.InvalidConfig("memory.scopes: unknown scope " + name)
		}
	}
	switch c.Permissions.Mode {
	case "", "readonly", "ask", "auto-edit", "auto", "yolo":
	default:
		return errx.InvalidConfig("permissions.mode invalid: " + c.Permissions.Mode)
	}
	switch c.Permissions.Unattended {
	case "", "wait", "deny-readonly", "deny-all":
	default:
		return errx.InvalidConfig("permissions.unattended invalid: " + c.Permissions.Unattended)
	}
	switch c.Sandbox.Mode {
	case "", "read-only", "workspace-write", "full-access":
	default:
		return errx.InvalidConfig("sandbox.mode invalid: " + c.Sandbox.Mode)
	}
	switch c.Sandbox.Net {
	case "", "deny", "allow":
	default:
		return errx.InvalidConfig("sandbox.net invalid: " + c.Sandbox.Net)
	}
	if c.Context.TemplateVer < 0 {
		return errx.InvalidConfig("context.template_ver invalid")
	}
	if c.Context.CacheTailN < 0 {
		return errx.InvalidConfig("context.cache_tail_n invalid")
	}
	return nil
}

func validHeaderName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, ch := range s {
		if !(ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
			return false
		}
	}
	return true
}

func IsSecretRef(v string) bool  { return strings.HasPrefix(v, "secret://") }
func SecretName(v string) string { return strings.TrimPrefix(v, "secret://") }

// TrustFingerprint hashes project-scoped config files (Plan 04 §5).
// Only trust-relevant paths are hashed: volatile workspace state under
// .nekomata (snapshots, workspaces.json, tmp) is excluded so that taking
// snapshots or adding workspaces does not invalidate trust and force the
// workspace back into read-only + re-approval on every start.
func TrustFingerprint(projectRoot string) (string, error) {
	var rels []string
	add := func(pattern string) {
		matches, _ := filepath.Glob(filepath.Join(projectRoot, pattern))
		for _, m := range matches {
			if rel, err := filepath.Rel(projectRoot, m); err == nil {
				if isTrustVolatile(rel) {
					continue
				}
				rels = append(rels, rel)
			}
		}
	}
	add("config.toml")
	add("mcp.json")
	add("AGENTS.md")
	add("CLAUDE.md")
	for _, dir := range []string{".nekomata", "hooks", "skills", ".agents"} {
		root := filepath.Join(projectRoot, dir)
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				// Prune volatile state dirs entirely: snapshot object stores
				// can hold thousands of files and must never be walked on
				// the workspace/list hot path (sidebar freeze).
				if rel, rerr := filepath.Rel(projectRoot, p); rerr == nil {
					if slash := filepath.ToSlash(rel); slash == ".nekomata/snapshots" ||
						slash == ".nekomata/tmp" {
						return filepath.SkipDir
					}
				}
				return nil
			}
			if rel, err := filepath.Rel(projectRoot, p); err == nil {
				if isTrustVolatile(rel) {
					return nil
				}
				rels = append(rels, rel)
			}
			return nil
		})
	}
	sort.Strings(rels)
	h := sha256.New()
	for _, r := range rels {
		full := filepath.Join(projectRoot, r)
		data, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		h.Write([]byte(r))
		h.Write([]byte{0})
		sum := sha256.Sum256(data)
		h.Write(sum[:])
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// isTrustVolatile reports workspace state that must not invalidate trust.
// Snapshots, workspaces.json and tmp files change during normal turns;
// hashing them would flip the fingerprint after every turn and force the
// workspace back into read-only + re-approval on every start.
func isTrustVolatile(rel string) bool {
	slash := filepath.ToSlash(rel)
	if slash == ".nekomata/workspaces.json" {
		return true
	}
	if slash == ".nekomata/snapshots" || strings.HasPrefix(slash, ".nekomata/snapshots/") {
		return true
	}
	if slash == ".nekomata/tmp" || strings.HasPrefix(slash, ".nekomata/tmp/") {
		return true
	}
	if strings.HasSuffix(slash, ".tmp") || strings.HasSuffix(slash, ".log") {
		return true
	}
	base := slash
	if i := strings.LastIndexByte(slash, '/'); i >= 0 {
		base = slash[i+1:]
	}
	if strings.HasPrefix(base, ".nk-snap-") || strings.HasPrefix(base, ".fs-write-") {
		return true
	}
	return false
}

// Service exposes a merged config view with hot reload (Plan 04 §6/§7).
type Service struct {
	mu          sync.RWMutex
	globalPath  string
	projectPath string
	cfg         Config
	version     int64
	lastMtimes  map[string]time.Time
	Notify      func(Config) // called at Turn boundaries by subscribers
}

func NewService(globalPath, projectPath string) (*Service, error) {
	s := &Service{globalPath: globalPath, projectPath: projectPath, lastMtimes: map[string]time.Time{}}
	if err := s.Reload(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) Reload() error {
	cfg, err := LoadLayers(s.globalPath, s.projectPath)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cfg = cfg
	s.version++
	s.mu.Unlock()
	return nil
}

func (s *Service) GlobalPath() string  { return s.globalPath }
func (s *Service) ProjectPath() string { return s.projectPath }

func (s *Service) Read() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

func (s *Service) Version() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.version
}

// ReadFor applies session/turn overrides (strictest-wins for permissions).
func (s *Service) ReadFor(overrides map[string]any) (Config, error) {
	base := s.Read()
	return ApplyOverrides(base, overrides)
}

// Watch polls mtimes (fsnotify-free fallback) and reports changed versions at
// Turn boundaries. Stop by cancelling ctx.
func (s *Service) Watch(ctx context.Context) <-chan int64 {
	ch := make(chan int64, 1)
	go func() {
		defer close(ch)
		t := time.NewTicker(500 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				changed := false
				for _, p := range []string{s.globalPath, s.projectPath} {
					if p == "" {
						continue
					}
					fi, err := os.Stat(p)
					var mt time.Time
					if err == nil {
						mt = fi.ModTime()
					}
					s.mu.Lock()
					if !mt.Equal(s.lastMtimes[p]) {
						s.lastMtimes[p] = mt
						changed = true
					}
					s.mu.Unlock()
				}
				if !changed {
					continue
				}
				if err := s.Reload(); err != nil {
					continue // keep old config; caller surfaces notice via Notify error channel in higher layer
				}
				select {
				case ch <- s.Version():
				default:
				}
			}
		}
	}()
	return ch
}

func (s *Service) Set(cfg Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = cfg
	s.version++
}
