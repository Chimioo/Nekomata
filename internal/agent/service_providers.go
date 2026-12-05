package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"nekomata/api"
	"nekomata/internal/config"
	"nekomata/internal/errx"
	"nekomata/internal/obs"
	"nekomata/internal/provider"
)

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// defaultProvider resolves the default provider/model: profiles.default first,
// then the first provider in the hub. Empty means no provider configured.
func (s *Service) defaultProvider() (string, string) {
	if s.Cfg != nil {
		cfg := s.Cfg.Read()
		if ref, ok := cfg.Profiles["default"]; ok && ref.Provider != "" {
			return ref.Provider, ref.Model
		}
	}
	if s.R != nil && s.R.hub != nil {
		if list := s.R.hub.List(); len(list) > 0 {
			model := ""
			if len(list[0].Models) > 0 {
				model = list[0].Models[0]
			}
			return list[0].ID, model
		}
	}
	return "", ""
}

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

// ProviderSetSecret stores one secret in memory and, when persist is true,
// also writes it to the secret-store directory (0600) so a Core restart
// keeps the key. The plaintext value never leaves this call (gateway audit
// skips provider/setSecret params; obs.Redact is defense in depth).
func (s *Service) ProviderSetSecret(name, value string, persist bool) error {
	if s.Secrets == nil {
		return errx.InvalidConfig("secret store unavailable")
	}
	if name == "" {
		return errx.InvalidConfig("secret name required")
	}
	if s.Secrets.Mem == nil {
		s.Secrets.Mem = map[string]string{}
	}
	s.Secrets.Mem[name] = value
	if persist && s.Secrets.Dir != "" {
		if err := os.MkdirAll(s.Secrets.Dir, 0700); err != nil {
			return errx.Wrap(errx.KindInternal, "mkdir secrets", err)
		}
		tmp := filepath.Join(s.Secrets.Dir, name+".tmp")
		if err := os.WriteFile(tmp, []byte(value), 0600); err != nil {
			return errx.Wrap(errx.KindInternal, "write secret", err)
		}
		if err := os.Rename(tmp, filepath.Join(s.Secrets.Dir, name)); err != nil {
			return errx.Wrap(errx.KindInternal, "write secret", err)
		}
	}
	// Rebuild the hub so the new key takes effect immediately.
	_ = s.SyncProviders()
	return nil
}

var providerIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

var allowedAPITypes = map[string]bool{
	"": true, "openai": true, "openai-chat": true, "openai-responses": true,
	"anthropic": true, "gemini": true, "compat": true,
}

func validateProviderSave(id string, cfgMap map[string]any) error {
	if !providerIDRe.MatchString(id) {
		return errx.InvalidConfig("provider id must match [A-Za-z0-9_-]{1,64}")
	}
	str := func(m map[string]any, k string) string {
		if v, ok := m[k].(string); ok {
			return v
		}
		return ""
	}
	apiType := str(cfgMap, "api_type")
	if !allowedAPITypes[apiType] {
		return errx.InvalidConfig("api_type must be one of openai-chat|openai-responses|anthropic|gemini|compat")
	}
	base := str(cfgMap, "base_url")
	if base == "" {
		return errx.InvalidConfig("base_url required")
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errx.InvalidConfig("base_url must be an http(s) URL")
	}
	rawModels, ok := cfgMap["models"].(map[string]any)
	if !ok || len(rawModels) == 0 {
		return errx.InvalidConfig("at least one model required")
	}
	for name := range rawModels {
		if name == "" || len(name) > 128 {
			return errx.InvalidConfig("model id must be 1..128 chars")
		}
	}
	if hdrs, ok := cfgMap["headers"].(map[string]any); ok {
		for k, v := range hdrs {
			if k == "" || len(k) > 64 {
				return errx.InvalidConfig("bad header name")
			}
			if _, ok := v.(string); !ok {
				return errx.InvalidConfig("header values must be strings")
			}
		}
	}
	return nil
}

// ProviderSave replaces one provider table (global scope) and hot-reloads the
// hub. cfgMap uses snake_case TOML keys (api_type, base_url, auth, headers,
// body_merge, models, ...). Secrets are set separately via ProviderSetSecret.
func (s *Service) ProviderSave(providerID string, cfgMap map[string]any) (int64, error) {
	if s.Cfg == nil {
		return 0, errx.InvalidConfig("config service unavailable")
	}
	if cfgMap == nil {
		return 0, errx.InvalidConfig("provider config required")
	}
	if err := validateProviderSave(providerID, cfgMap); err != nil {
		return 0, err
	}
	path := s.Cfg.GlobalPath()
	if path == "" {
		return 0, errx.InvalidConfig("global config path unavailable")
	}
	if _, ok := cfgMap["auth"].(map[string]any); !ok {
		cfgMap["auth"] = map[string]any{
			"secret_ref": "secret://" + providerID,
			"header":     "Authorization",
			"scheme":     "Bearer",
		}
	}
	if err := config.WriteProvider(path, providerID, cfgMap); err != nil {
		return 0, err
	}
	if err := s.Cfg.Reload(); err != nil {
		return 0, err
	}
	_ = s.SyncProviders()
	return s.Cfg.Version(), nil
}

// ProviderDelete removes one provider from the global config and the hub.
// Deleting a provider referenced by profiles.default is allowed; turns fall
// back to server defaults until the UI picks a new default.
func (s *Service) ProviderDelete(providerID string) (int64, error) {
	if s.Cfg == nil {
		return 0, errx.InvalidConfig("config service unavailable")
	}
	if !providerIDRe.MatchString(providerID) {
		return 0, errx.InvalidConfig("provider id must match [A-Za-z0-9_-]{1,64}")
	}
	path := s.Cfg.GlobalPath()
	if path == "" {
		return 0, errx.InvalidConfig("global config path unavailable")
	}
	if err := config.DeleteProvider(path, providerID); err != nil {
		return 0, err
	}
	if err := s.Cfg.Reload(); err != nil {
		return 0, err
	}
	_ = s.SyncProviders()
	return s.Cfg.Version(), nil
}

// ProviderFetchModels lists upstream model ids for OpenAI-compatible
// endpoints (GET {base_url}/models). anthropic/gemini have no compatible
// catalog endpoint and report an invalid_request error so the UI falls back
// to manual entry. apiKey is write-only (never logged or stored).
func (s *Service) ProviderFetchModels(providerID, baseURL, apiKey, apiType string) (map[string]any, error) {
	return s.ProviderFetchModelsWithOpts(providerID, baseURL, apiKey, apiType, true)
}

func (s *Service) ProviderFetchModelsWithOpts(providerID, baseURL, apiKey, apiType string, allowPrivate bool) (map[string]any, error) {
	if s.Cfg != nil && providerID != "" {
		if pc, ok := s.Cfg.Read().Providers[providerID]; ok {
			if baseURL == "" {
				baseURL = pc.BaseURL
			}
			if apiType == "" {
				apiType = pc.APIType
			}
			if !allowPrivate {
				allowPrivate = pc.UnsafeOverride
			}
			if apiKey == "" && s.Secrets != nil {
				if v, ok := config.ExpandSecretRef(pc.Auth.SecretRef, s.Secrets); ok {
					apiKey = v
				}
			}
		}
	}
	if baseURL == "" {
		return nil, errx.InvalidConfig("base_url required")
	}
	switch apiType {
	case "", "openai", "openai-chat", "openai-responses", "compat":
	default:
		return nil, errx.New(errx.KindProvider, "model discovery only supports OpenAI-compatible endpoints")
	}
	endpoint := strings.TrimSuffix(strings.TrimSpace(baseURL), "/") + "/models"
	var client *http.Client
	if allowPrivate {
		client = &http.Client{Timeout: 15 * time.Second}
	} else {
		// Model discovery may target a local compat server (Ollama/LM Studio on
		// loopback); LAN/cloud-metadata stay denied (SSRF protection).
		if err := obs.CheckOutboundHost(context.Background(), hostOf(endpoint), true); err != nil {
			return nil, errx.New(errx.KindProvider, err.Error())
		}
		client = obs.NewSSRFClient(15*time.Second, true)
	}
	req, err := http.NewRequestWithContext(context.Background(), "GET", endpoint, nil)
	if err != nil {
		return nil, errx.New(errx.KindProvider, err.Error())
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errx.New(errx.KindProvider, err.Error())
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, errx.New(errx.KindProvider, fmt.Sprintf("upstream %d", resp.StatusCode))
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, errx.New(errx.KindProvider, "bad upstream models payload")
	}
	ids := make([]string, 0, len(body.Data))
	for _, d := range body.Data {
		if d.ID != "" {
			ids = append(ids, d.ID)
		}
	}
	sort.Strings(ids)
	return map[string]any{"models": ids, "count": len(ids)}, nil
}

// adapterBaseCaps mirrors each adapter's default caps so per-model overrides
// inherit sane tool/vision flags when the provider has no global caps.
func adapterBaseCaps(apiType string) provider.ModelCaps {
	switch apiType {
	case "openai-responses":
		return provider.ModelCaps{Context: 128000, MaxOutput: 8192, Vision: true, ToolUse: true, Reasoning: true, Cache: true}
	case "anthropic":
		return provider.ModelCaps{Context: 200000, MaxOutput: 8192, Vision: true, ToolUse: true, Reasoning: true, Cache: true}
	case "gemini":
		return provider.ModelCaps{Context: 1000000, MaxOutput: 8192, Vision: true, ToolUse: true, Reasoning: true, Cache: true}
	default:
		return provider.ModelCaps{Context: 128000, MaxOutput: 4096, Vision: true, ToolUse: true}
	}
}

// ToProviderConfig converts one config-layer provider entry into the
// provider-layer dial config (shared by Core boot and live SyncProviders).
func ToProviderConfig(id string, pc config.ProviderCfg, secrets *config.SecretStore) provider.Config {
	p := provider.Config{
		ID: id, APIType: pc.APIType, BaseURL: pc.BaseURL, FullURL: pc.FullURL,
		Headers:   config.ExpandMap(pc.Headers, secrets, ""),
		Query:     config.ExpandMap(pc.Query, secrets, ""),
		BodyMerge: pc.BodyMerge,
		Compat: provider.Compat{
			MergeConsecutiveUser: pc.Compat.MergeConsecutiveUser,
			SystemAsUser:         pc.Compat.SystemAsUser,
			ParallelToolCalls:    pc.Compat.ParallelToolCalls,
			StrictAlternation:    pc.Compat.StrictAlternation,
			ReasoningField:       pc.Compat.ReasoningField,
		},
	}
	if pc.UserAgent != "" {
		if p.Headers == nil {
			p.Headers = map[string]string{}
		}
		if _, ok := p.Headers["User-Agent"]; !ok {
			p.Headers["User-Agent"] = pc.UserAgent
		}
	}
	if pc.Auth.SecretRef != "" {
		if v, ok := config.ExpandSecretRef(pc.Auth.SecretRef, secrets); ok {
			p.APIKey = v
			if pc.Auth.Header != "" {
				if p.Headers == nil {
					p.Headers = map[string]string{}
				}
				val := v
				if pc.Auth.Scheme != "" {
					val = pc.Auth.Scheme + " " + v
				}
				p.Headers[pc.Auth.Header] = val
				p.APIKey = ""
			}
		}
	}
	for _, op := range pc.BodyOps {
		p.BodyOps = append(p.BodyOps, provider.BodyOp{Op: op.Op, Path: op.Path, Value: op.Value, From: op.From})
	}
	base := adapterBaseCaps(pc.APIType)
	hasGlobal := false
	if pc.Caps != nil {
		c := *pc.Caps
		if c.Context != 0 {
			base.Context = c.Context
		}
		if c.MaxOutput != 0 {
			base.MaxOutput = c.MaxOutput
		}
		base.Vision = c.Vision
		base.ToolUse = c.ToolUse
		base.Reasoning = c.Reasoning
		base.Cache = c.Cache
		base.StrictAlternation = c.StrictAlternation
		hasGlobal = true
		p.Caps = base
		p.HasCaps = true
		p.MaxOutput = base.MaxOutput
	}
	if len(pc.Models) > 0 {
		p.PerModel = map[string]provider.ModelCaps{}
		p.PerModelReasoningLevel = map[string]string{}
		p.AllowPrivateNetwork = true
		for name, mo := range pc.Models {
			m := base
			if mo.Context != 0 {
				m.Context = mo.Context
			}
			if mo.MaxOutput != 0 {
				m.MaxOutput = mo.MaxOutput
			}
			if mo.Vision != nil {
				m.Vision = *mo.Vision
			}
			if mo.Reasoning != nil {
				m.Reasoning = *mo.Reasoning
			}
			if mo.Cache != nil {
				m.Cache = *mo.Cache
			}
			if mo.StrictAlternation != nil {
				m.StrictAlternation = *mo.StrictAlternation
			}
			p.PerModel[name] = m
			if mo.ReasoningLevel != "" {
				p.PerModelReasoningLevel[name] = mo.ReasoningLevel
			}
		}
	}
	_ = hasGlobal
	return p
}

// SyncProviders rebuilds the provider hub from the current config + secrets
// (provider/save|delete|setSecret and the file watcher all funnel here).
// Unknown hub implementations (test fakes) are left untouched. Invalid
// providers are skipped so one bad entry cannot take down the rest.
func (s *Service) SyncProviders() error {
	if s.Cfg == nil || s.R == nil || s.R.hub == nil {
		return nil
	}
	hub, ok := s.R.hub.(*provider.HubImpl)
	if !ok {
		return nil
	}
	cfg := s.Cfg.Read()
	for _, in := range hub.List() {
		if _, ok := cfg.Providers[in.ID]; !ok {
			hub.Remove(in.ID)
		}
	}
	var firstErr error
	for id, pc := range cfg.Providers {
		pcap := ToProviderConfig(id, pc, s.Secrets)
		p, err := provider.New(pcap)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		var models []string
		for m := range pc.Models {
			models = append(models, m)
		}
		sort.Strings(models)
		if len(models) == 0 {
			models = []string{"default"}
		}
		hub.Replace(id, p, models)
	}
	return firstErr
}
