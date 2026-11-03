package config

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"nekomata/internal/errx"
)

type Config struct {
	Version     int64                  `json:"version"`
	Providers   map[string]ProviderCfg `json:"providers"`
	Profiles    map[string]ProfileRef  `json:"profiles"`
	MCP         MCPGlobal              `json:"mcp"`
	Skills      SkillCfg               `json:"skills"`
	Hooks       []HookCfg              `json:"hooks"`
	Memory      MemoryCfg              `json:"memory"`
	Permissions PermCfg                `json:"permissions"`
	Sandbox     SandboxCfg             `json:"sandbox"`
	Context     ContextCfg             `json:"context"`
	Server      ServerCfg              `json:"server"`
	Privacy     PrivacyCfg             `json:"privacy"`
}

type ProviderCfg struct {
	APIType   string            `json:"api_type"`
	BaseURL   string            `json:"base_url"`
	Auth      AuthCfg           `json:"auth"`
	Headers   map[string]string `json:"headers"`
	Query     map[string]string `json:"query"`
	BodyMerge map[string]any    `json:"body_merge"`
	UnsafeOverride bool         `json:"unsafe_override"`
	Models    map[string]ModelOverride `json:"models"`
}

type AuthCfg struct {
	SecretRef string `json:"secret_ref"`
	Header    string `json:"header"`
	Scheme    string `json:"scheme"`
}

type ModelOverride struct {
	Context   int `json:"context"`
	MaxOutput int `json:"max_output"`
}

type ProfileRef struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

type MCPGlobal struct {
	Servers map[string]MCPServer `json:"servers"`
}

type MCPServer struct {
	Command string `json:"command"`
	URL     string `json:"url"`
}

type SkillCfg struct {
	ExtraRoots []string `json:"extra_roots"`
}

type HookCfg struct {
	Name    string `json:"name"`
	Event   string `json:"event"`
	Command string `json:"command"`
}

type MemoryCfg struct {
	Enabled  bool `json:"enabled"`
	TopK     int  `json:"top_k"`
	InjectBudgetTokens int `json:"inject_budget_tokens"`
}

type PermCfg struct {
	Mode       string `json:"mode"`
	Unattended string `json:"unattended"`
}

type SandboxCfg struct {
	Mode string `json:"mode"`
}

type ContextCfg struct {
	CompactThreshold float64 `json:"compact_threshold"`
	ReserveOutput    int     `json:"reserve_output"`
	KeepTurns        int     `json:"keep_turns"`
	KeepFracMax      float64 `json:"keep_frac_max"`
	L1ArchiveBytes   int     `json:"l1_archive_bytes"`
	TemplateVer      int     `json:"template_ver"`
}

type ServerCfg struct {
	Listen string `json:"listen"`
	TLS    bool   `json:"tls"`
	Relay  string `json:"relay"`
}

type PrivacyCfg struct {
	RetainRequests int `json:"retain_requests"`
	TTLDays        int `json:"ttl_days"`
}

func Defaults() Config {
	return Config{
		Providers: map[string]ProviderCfg{},
		Profiles:  map[string]ProfileRef{},
		MCP:       MCPGlobal{Servers: map[string]MCPServer{}},
		Memory:    MemoryCfg{Enabled: true, TopK: 5, InjectBudgetTokens: 1500},
		Permissions: PermCfg{Mode: "ask", Unattended: "wait"},
		Sandbox:   SandboxCfg{Mode: "workspace-write"},
		Context:   ContextCfg{CompactThreshold: 0.8, ReserveOutput: 4096, KeepTurns: 1, KeepFracMax: 0.2, L1ArchiveBytes: 8192, TemplateVer: 1},
		Server:    ServerCfg{Listen: "127.0.0.1:7788"},
		Privacy:   PrivacyCfg{RetainRequests: 20, TTLDays: 7},
	}
}

func LoadFile(path string) (Config, error) {
	cfg := Defaults()
	if path == "" {
		return cfg, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, errx.Wrap(errx.KindInternal, "read config", err)
	}
	m, err := decodeTOML(string(data))
	if err != nil {
		return cfg, errx.Wrap(errx.KindInvalidConfig, fmt.Sprintf("bad TOML %s: %v", path, err), err)
	}
	if err := mapToConfig(m, &cfg); err != nil {
		return cfg, errx.Wrap(errx.KindInvalidConfig, fmt.Sprintf("bad config %s: %v", path, err), err)
	}
	if err := Validate(cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func strMap(m map[string]any) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

func mapToConfig(m map[string]any, cfg *Config) error {
	getMap := func(key string) map[string]any {
		if v, ok := m[key].(map[string]any); ok {
			return v
		}
		return nil
	}
	if pm, ok := m["permissions"].(map[string]any); ok {
		if v, ok := pm["mode"].(string); ok {
			cfg.Permissions.Mode = v
		}
		if v, ok := pm["unattended"].(string); ok {
			cfg.Permissions.Unattended = v
		}
	}
	if sm, ok := m["sandbox"].(map[string]any); ok {
		if v, ok := sm["mode"].(string); ok {
			cfg.Sandbox.Mode = v
		}
	}
	if mm, ok := m["memory"].(map[string]any); ok {
		if v, ok := mm["enabled"].(bool); ok {
			cfg.Memory.Enabled = v
		}
		if v, ok := mm["top_k"].(int64); ok {
			cfg.Memory.TopK = int(v)
		}
		if v, ok := mm["inject_budget_tokens"].(int64); ok {
			cfg.Memory.InjectBudgetTokens = int(v)
		}
	}
	if cm, ok := m["context"].(map[string]any); ok {
		if v, ok := cm["compact_threshold"].(float64); ok {
			cfg.Context.CompactThreshold = v
		}
		if v, ok := cm["reserve_output"].(int64); ok {
			cfg.Context.ReserveOutput = int(v)
		}
		if v, ok := cm["keep_turns"].(int64); ok {
			cfg.Context.KeepTurns = int(v)
		}
		if v, ok := cm["l1_archive_bytes"].(int64); ok {
			cfg.Context.L1ArchiveBytes = int(v)
		}
		if v, ok := cm["template_ver"].(int64); ok {
			cfg.Context.TemplateVer = int(v)
		}
	}
	if sv, ok := m["server"].(map[string]any); ok {
		if v, ok := sv["listen"].(string); ok {
			cfg.Server.Listen = v
		}
		if v, ok := sv["tls"].(bool); ok {
			cfg.Server.TLS = v
		}
		if v, ok := sv["relay"].(string); ok {
			cfg.Server.Relay = v
		}
	}
	if pv, ok := m["privacy"].(map[string]any); ok {
		if v, ok := pv["retain_requests"].(int64); ok {
			cfg.Privacy.RetainRequests = int(v)
		}
		if v, ok := pv["ttl_days"].(int64); ok {
			cfg.Privacy.TTLDays = int(v)
		}
	}
	_ = getMap
	// providers: [providers.NAME] + nested auth/headers/query
	if provs, ok := m["providers"].(map[string]any); ok {
		if cfg.Providers == nil {
			cfg.Providers = map[string]ProviderCfg{}
		}
		for name, raw := range provs {
			sub, _ := raw.(map[string]any)
			p := cfg.Providers[name]
			if p.Headers == nil {
				p.Headers = map[string]string{}
			}
			if p.Query == nil {
				p.Query = map[string]string{}
			}
			if p.BodyMerge == nil {
				p.BodyMerge = map[string]any{}
			}
			if p.Models == nil {
				p.Models = map[string]ModelOverride{}
			}
			for k, v := range sub {
				switch k {
				case "api_type":
					if s, ok := v.(string); ok {
						p.APIType = s
					}
				case "base_url":
					if s, ok := v.(string); ok {
						p.BaseURL = s
					}
				case "unsafe_override":
					if b, ok := v.(bool); ok {
						p.UnsafeOverride = b
					}
				case "auth":
					if am, ok := v.(map[string]any); ok {
						if s, ok := am["secret_ref"].(string); ok {
							p.Auth.SecretRef = s
						}
						if s, ok := am["header"].(string); ok {
							p.Auth.Header = s
						}
						if s, ok := am["scheme"].(string); ok {
							p.Auth.Scheme = s
						}
					}
				case "headers", "query":
					if sm, ok := v.(map[string]any); ok {
						dst := p.Headers
						if k == "query" {
							dst = p.Query
						}
						for hk, hv := range sm {
							if hs, ok := hv.(string); ok {
								dst[hk] = hs
							}
						}
					}
				case "models":
					if mm, ok := v.(map[string]any); ok {
						for mn, mv := range mm {
							if mo, ok := mv.(map[string]any); ok {
								o := p.Models[mn]
								if c, ok := mo["context"].(int64); ok {
									o.Context = int(c)
								}
								if mo2, ok := mo["max_output"].(int64); ok {
									o.MaxOutput = int(mo2)
								}
								p.Models[mn] = o
							}
						}
					}
				}
			}
			cfg.Providers[name] = p
		}
	}
	return nil
}

func Merge(base, overlay Config) Config {
	out := base
	for k, v := range overlay.Providers {
		if out.Providers == nil {
			out.Providers = map[string]ProviderCfg{}
		}
		out.Providers[k] = v
	}
	for k, v := range overlay.Profiles {
		if out.Profiles == nil {
			out.Profiles = map[string]ProfileRef{}
		}
		out.Profiles[k] = v
	}
	for k, v := range overlay.MCP.Servers {
		if out.MCP.Servers == nil {
			out.MCP.Servers = map[string]MCPServer{}
		}
		out.MCP.Servers[k] = v
	}
	if len(overlay.Hooks) > 0 {
		out.Hooks = append(out.Hooks, overlay.Hooks...)
	}
	if overlay.Memory.TopK != 0 {
		out.Memory = overlay.Memory
	}
	if overlay.Permissions.Mode != "" {
		out.Permissions = overlay.Permissions
	}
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
	return out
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
			if len(hk) == 0 || len(hk) > 64 {
				return errx.InvalidConfig("bad header name: " + hk)
			}
			for _, ch := range hk {
				if !(ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
					return errx.InvalidConfig("bad header name: " + hk)
				}
			}
		}
	}
	for i, h := range c.Hooks {
		if h.Command == "" {
			return errx.InvalidConfig(fmt.Sprintf("hooks[%d]: command required", i))
		}
	}
	for name, m := range c.MCP.Servers {
		if m.URL == "" && m.Command == "" {
			return errx.InvalidConfig(fmt.Sprintf("mcp %s: url/command required", name))
		}
	}
	if c.Memory.TopK < 0 || c.Memory.TopK > 20 {
		return errx.InvalidConfig("memory.top_k must be 0..20")
	}
	switch c.Permissions.Mode {
	case "", "readonly", "ask", "auto-edit", "auto", "yolo":
	default:
		return errx.InvalidConfig("permissions.mode invalid: " + c.Permissions.Mode)
	}
	switch c.Sandbox.Mode {
	case "", "read-only", "workspace-write", "full-access":
	default:
		return errx.InvalidConfig("sandbox.mode invalid: " + c.Sandbox.Mode)
	}
	return nil
}

func IsSecretRef(v string) bool { return strings.HasPrefix(v, "secret://") }
func SecretName(v string) string { return strings.TrimPrefix(v, "secret://") }

func TrustFingerprint(projectRoot string) (string, error) {
	var rels []string
	add := func(pattern string) {
		matches, _ := filepath.Glob(filepath.Join(projectRoot, pattern))
		for _, m := range matches {
			if rel, err := filepath.Rel(projectRoot, m); err == nil {
				rels = append(rels, rel)
			}
		}
	}
	add("config.toml")
	add("mcp.json")
	add("AGENTS.md")
	for _, dir := range []string{"hooks", "skills"} {
		_ = filepath.WalkDir(filepath.Join(projectRoot, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if rel, err := filepath.Rel(projectRoot, p); err == nil {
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

