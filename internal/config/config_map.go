package config

import "fmt"

// applyMap applies one configuration layer (TOML map or JSON override map) onto
// cfg. Scalar keys replace; maps deep-merge; lists replace unless the layer
// uses the documented *_append form (Plan 04 §1).
func applyMap(m map[string]any, c *Config) error {
	if m == nil {
		return nil
	}
	if v, ok := asInt(m["version"]); ok {
		c.Version = int(v)
	}
	if pm, ok := asMap(m["providers"]); ok {
		if c.Providers == nil {
			c.Providers = map[string]ProviderCfg{}
		}
		for name, raw := range pm {
			sub, ok := asMap(raw)
			if !ok {
				return fmt.Errorf("providers.%s must be a table", name)
			}
			p := c.Providers[name]
			applyProvider(sub, &p)
			c.Providers[name] = p
		}
	}
	if pm, ok := asMap(m["profiles"]); ok {
		if c.Profiles == nil {
			c.Profiles = map[string]ProfileRef{}
		}
		for name, raw := range pm {
			sub, ok := asMap(raw)
			if !ok {
				continue
			}
			ref := c.Profiles[name]
			if v, ok := asString(sub["provider"]); ok {
				ref.Provider = v
			}
			if v, ok := asString(sub["model"]); ok {
				ref.Model = v
			}
			c.Profiles[name] = ref
		}
	}
	if rm, ok := m["recent_models"].([]any); ok {
		out := make([]ProfileRef, 0, len(rm))
		for _, raw := range rm {
			sub, ok := asMap(raw)
			if !ok {
				continue
			}
			var ref ProfileRef
			if v, ok := asString(sub["provider"]); ok {
				ref.Provider = v
			}
			if v, ok := asString(sub["model"]); ok {
				ref.Model = v
			}
			if ref.Provider != "" && ref.Model != "" {
				out = append(out, ref)
			}
		}
		c.RecentModels = out
	}
	if mm, ok := asMap(m["mcp"]); ok {
		applyMCP(mm, c)
	}
	if sm, ok := asMap(m["skills"]); ok {
		applySkills(sm, c)
	}
	if hk, ok := m["hooks"].([]any); ok {
		for _, raw := range hk {
			sub, ok := asMap(raw)
			if !ok {
				continue
			}
			h, err := hookFromMap(sub)
			if err != nil {
				return err
			}
			c.Hooks = append(c.Hooks, h)
		}
	}
	if mm, ok := asMap(m["memory"]); ok {
		applyMemory(mm, c)
	}
	if pm, ok := asMap(m["permissions"]); ok {
		applyPermissions(pm, c)
	}
	if sm, ok := asMap(m["sandbox"]); ok {
		if v, ok := asString(sm["mode"]); ok {
			c.Sandbox.Mode = v
		}
		if v, ok := asString(sm["net"]); ok {
			c.Sandbox.Net = v
		}
		if v, ok := asStrings(sm["allow_net"]); ok {
			c.Sandbox.AllowNet = v
		}
	}
	if cm, ok := asMap(m["context"]); ok {
		applyContext(cm, c)
	}
	if sm, ok := asMap(m["server"]); ok {
		applyStringField(sm, "listen", &c.Server.Listen)
		applyStringField(sm, "uds_path", &c.Server.UDSPath)
		applyStringField(sm, "tls_cert", &c.Server.TLSCert)
		applyStringField(sm, "tls_key", &c.Server.TLSKey)
		applyStringField(sm, "relay", &c.Server.Relay)
		applyStringField(sm, "relay_id", &c.Server.RelayID)
		if v, ok := asBool(sm["tls"]); ok {
			c.Server.TLS = v
		}
	}
	if pm, ok := asMap(m["privacy"]); ok {
		if v, ok := asInt(pm["retain_requests"]); ok {
			c.Privacy.RetainRequests = int(v)
		}
		if v, ok := asInt(pm["ttl_days"]); ok {
			c.Privacy.TTLDays = int(v)
		}
		if v, ok := asBool(pm["inspect_enabled"]); ok {
			c.Privacy.InspectEnabled = v
		}
	}
	return nil
}

func applyProvider(sub map[string]any, p *ProviderCfg) {
	applyStringField(sub, "display_name", &p.DisplayName)
	applyStringField(sub, "remark", &p.Remark)
	applyStringField(sub, "homepage", &p.Homepage)
	applyStringField(sub, "api_type", &p.APIType)
	applyStringField(sub, "base_url", &p.BaseURL)
	applyStringField(sub, "user_agent", &p.UserAgent)
	if v, ok := asBool(sub["full_url"]); ok {
		p.FullURL = v
	}
	if v, ok := asBool(sub["unsafe_override"]); ok {
		p.UnsafeOverride = v
	}
	if am, ok := asMap(sub["auth"]); ok {
		applyStringField(am, "secret_ref", &p.Auth.SecretRef)
		applyStringField(am, "header", &p.Auth.Header)
		applyStringField(am, "scheme", &p.Auth.Scheme)
	}
	if hm, ok := asMap(sub["headers"]); ok {
		p.Headers = mergeStringMap(p.Headers, flatStrings(hm))
	}
	if qm, ok := asMap(sub["query"]); ok {
		p.Query = mergeStringMap(p.Query, flatStrings(qm))
	}
	if bm, ok := asMap(sub["body_merge"]); ok {
		p.BodyMerge = mergeAnyMap(p.BodyMerge, bm)
	}
	if ops, ok := sub["body_ops"].([]any); ok {
		var list []JSONPatchOp
		for _, raw := range ops {
			om, ok := asMap(raw)
			if !ok {
				continue
			}
			var op JSONPatchOp
			applyStringField(om, "op", &op.Op)
			applyStringField(om, "path", &op.Path)
			applyStringField(om, "from", &op.From)
			op.Value = om["value"]
			list = append(list, op)
		}
		p.BodyOps = list
	}
	if cm, ok := asMap(sub["compat"]); ok {
		applyStringField(cm, "max_tokens_field", &p.Compat.MaxTokensField)
		applyStringField(cm, "reasoning_field", &p.Compat.ReasoningField)
		applyBoolField(cm, "supports_developer_role", &p.Compat.SupportsDeveloperRole)
		applyBoolField(cm, "tool_choice", &p.Compat.ToolChoice)
		applyBoolField(cm, "merge_consecutive_user", &p.Compat.MergeConsecutiveUser)
		applyBoolField(cm, "system_as_user", &p.Compat.SystemAsUser)
		applyBoolField(cm, "parallel_tool_calls", &p.Compat.ParallelToolCalls)
		applyBoolField(cm, "strip_unknown_params", &p.Compat.StripUnknownParams)
		applyBoolField(cm, "strict_alternation", &p.Compat.StrictAlternation)
	}
	if cm, ok := asMap(sub["caps"]); ok {
		caps := ModelCaps{}
		if p.Caps != nil {
			caps = *p.Caps
		}
		if v, ok := asInt(cm["context"]); ok {
			caps.Context = int(v)
		}
		if v, ok := asInt(cm["max_output"]); ok {
			caps.MaxOutput = int(v)
		}
		applyBoolField(cm, "vision", &caps.Vision)
		applyBoolField(cm, "tool_use", &caps.ToolUse)
		applyBoolField(cm, "reasoning", &caps.Reasoning)
		applyBoolField(cm, "cache", &caps.Cache)
		applyBoolField(cm, "strict_alternation", &caps.StrictAlternation)
		p.Caps = &caps
	}
	if nm, ok := asMap(sub["network"]); ok {
		applyStringField(nm, "proxy", &p.Network.Proxy)
		if v, ok := asInt(nm["connect_timeout_ms"]); ok {
			p.Network.ConnectTimeoutMs = int(v)
		}
		if v, ok := asInt(nm["first_token_timeout_ms"]); ok {
			p.Network.FirstTokenTimeoutMs = int(v)
		}
		if v, ok := asInt(nm["total_timeout_ms"]); ok {
			p.Network.TotalTimeoutMs = int(v)
		}
		if v, ok := asBool(nm["tls_insecure"]); ok {
			p.Network.TLSInsecure = v
		}
		if v, ok := asInt(nm["retry_max"]); ok {
			p.Network.RetryMax = int(v)
		}
		if v, ok := asStrings(nm["fallback"]); ok {
			p.Network.Fallback = v
		}
	}
	if mm, ok := asMap(sub["models"]); ok {
		if p.Models == nil {
			p.Models = map[string]ModelOverride{}
		}
		for name, raw := range mm {
			mo, ok := asMap(raw)
			if !ok {
				continue
			}
			cur := p.Models[name]
			applyStringField(mo, "display_name", &cur.DisplayName)
			applyStringField(mo, "reasoning_level", &cur.ReasoningLevel)
			if v, ok := asInt(mo["context"]); ok {
				cur.Context = int(v)
			}
			if v, ok := asInt(mo["max_output"]); ok {
				cur.MaxOutput = int(v)
			}
			if v, ok := asBoolPtr(mo["vision"]); ok {
				cur.Vision = v
			}
			if v, ok := asBoolPtr(mo["reasoning"]); ok {
				cur.Reasoning = v
			}
			if v, ok := asBoolPtr(mo["cache"]); ok {
				cur.Cache = v
			}
			if v, ok := asBoolPtr(mo["strict_alternation"]); ok {
				cur.StrictAlternation = v
			}
			p.Models[name] = cur
		}
	}
}

func applyMCP(mm map[string]any, c *Config) {
	serversRaw, ok := asMap(mm["servers"])
	if !ok {
		// Also accept [mcp.github] shorthand.
		serversRaw = mm
	}
	if c.MCP.Servers == nil {
		c.MCP.Servers = map[string]MCPServer{}
	}
	for name, raw := range serversRaw {
		sub, ok := asMap(raw)
		if !ok {
			continue
		}
		s := c.MCP.Servers[name]
		applyStringField(sub, "transport", &s.Transport)
		applyStringField(sub, "url", &s.URL)
		applyStringField(sub, "command", &s.Command)
		applyStringField(sub, "cwd", &s.CWD)
		applyStringField(sub, "startup_timeout", &s.StartupTimeout)
		applyStringField(sub, "tool_timeout", &s.ToolTimeout)
		applyStringField(sub, "approval", &s.Approval)
		applyStringField(sub, "auth", &s.Auth)
		applyStringField(sub, "run_on", &s.RunOn)
		applyStringField(sub, "scope", &s.Scope)
		if v, ok := asStrings(sub["args"]); ok {
			s.Args = v
		}
		if v, ok := asStrings(sub["env"]); ok {
			s.Env = v
		}
		if v, ok := asBool(sub["enabled"]); ok {
			s.Enabled = v
		}
		if v, ok := asBool(sub["eager"]); ok {
			s.Eager = v
		}
		if hm, ok := asMap(sub["headers"]); ok {
			s.Headers = mergeStringMap(s.Headers, flatStrings(hm))
		}
		if tm, ok := asMap(sub["tools"]); ok {
			if v, ok := asStrings(tm["allow"]); ok {
				s.Tools.Allow = v
			}
			if v, ok := asStrings(tm["deny"]); ok {
				s.Tools.Deny = v
			}
		}
		if om, ok := asMap(sub["oauth"]); ok {
			applyStringField(om, "client_id", &s.OAuth.ClientID)
			applyStringField(om, "device_url", &s.OAuth.DeviceURL)
			applyStringField(om, "token_url", &s.OAuth.TokenURL)
			applyStringField(om, "auth_url", &s.OAuth.AuthURL)
			if v, ok := asStrings(om["scopes"]); ok {
				s.OAuth.Scopes = v
			}
		}
		c.MCP.Servers[name] = s
	}
}

func applySkills(sm map[string]any, c *Config) {
	if v, ok := asStrings(sm["extra_roots"]); ok {
		c.Skills.ExtraRoots = v
	}
	if v, ok := asStrings(sm["extra_roots_append"]); ok {
		c.Skills.ExtraRoots = append(c.Skills.ExtraRoots, v...)
	}
	if v, ok := asBool(sm["hot_reload"]); ok {
		c.Skills.HotReload = v
	}
	if v, ok := asInt(sm["max_catalog_entries"]); ok {
		c.Skills.MaxCatalogEntries = int(v)
	}
}

func hookFromMap(sub map[string]any) (HookCfg, error) {
	var h HookCfg
	applyStringField(sub, "name", &h.Name)
	applyStringField(sub, "event", &h.Event)
	applyStringField(sub, "type", &h.Type)
	applyStringField(sub, "command", &h.Command)
	applyStringField(sub, "url", &h.URL)
	applyStringField(sub, "builtin", &h.Builtin)
	applyStringField(sub, "timeout", &h.Timeout)
	applyStringField(sub, "on_error", &h.OnError)
	applyStringField(sub, "scope", &h.Scope)
	if v, ok := asBoolPtr(sub["enabled"]); ok {
		h.Enabled = v
	}
	if mm, ok := asMap(sub["matcher"]); ok {
		applyStringField(mm, "tool", &h.Matcher.Tool)
		applyStringField(mm, "path", &h.Matcher.Path)
		applyStringField(mm, "mcp_server", &h.Matcher.MCPServer)
		applyStringField(mm, "mcpServer", &h.Matcher.MCPServer)
	}
	if h.Type == "" {
		h.Type = "command"
	}
	return h, nil
}

func applyMemory(mm map[string]any, c *Config) {
	if v, ok := asBool(mm["enabled"]); ok {
		c.Memory.Enabled = v
	}
	if v, ok := asInt(mm["top_k"]); ok {
		c.Memory.TopK = int(v)
	}
	if v, ok := asInt(mm["inject_budget_tokens"]); ok {
		c.Memory.InjectBudgetTokens = int(v)
	}
	if v, ok := asInt(mm["archived_after_days"]); ok {
		c.Memory.ArchivedAfterDays = int(v)
	}
	if v, ok := asInt(mm["min_use_count"]); ok {
		c.Memory.MinUseCount = int(v)
	}
	if sm, ok := asMap(mm["scopes"]); ok {
		if c.Memory.Scopes == nil {
			c.Memory.Scopes = map[string]MemoryScopeCfg{}
		}
		for name, raw := range sm {
			sub, ok := asMap(raw)
			if !ok {
				continue
			}
			sc := c.Memory.Scopes[name]
			if v, ok := asBool(sub["read"]); ok {
				sc.Read = v
			}
			if v, ok := asString(sub["write_mode"]); ok {
				sc.WriteMode = v
			}
			c.Memory.Scopes[name] = sc
		}
	}
}

func applyPermissions(pm map[string]any, c *Config) {
	applyStringField(pm, "mode", &c.Permissions.Mode)
	applyStringField(pm, "unattended", &c.Permissions.Unattended)
	applyStringField(pm, "approval_timeout", &c.Permissions.ApprovalTimeout)
	appendAll, _ := asBool(pm["append"])
	applyRuleList(pm, "allow", &c.Permissions.Allow, appendAll)
	applyRuleList(pm, "ask", &c.Permissions.Ask, appendAll)
	applyRuleList(pm, "deny", &c.Permissions.Deny, appendAll)
}

func applyRuleList(pm map[string]any, key string, dst *[]string, appendMode bool) {
	if v, ok := asStrings(pm[key+"_append"]); ok {
		*dst = append(*dst, v...)
		return
	}
	if v, ok := asStrings(pm[key]); ok {
		if appendMode {
			*dst = append(*dst, v...)
		} else {
			*dst = v
		}
	}
}

func applyContext(cm map[string]any, c *Config) {
	if v, ok := asFloat(cm["compact_threshold"]); ok {
		c.Context.CompactThreshold = v
	}
	if v, ok := asInt(cm["reserve_output"]); ok {
		c.Context.ReserveOutput = int(v)
	}
	if v, ok := asInt(cm["keep_turns"]); ok {
		c.Context.KeepTurns = int(v)
	}
	if v, ok := asFloat(cm["keep_frac_max"]); ok {
		c.Context.KeepFracMax = v
	}
	if v, ok := asInt(cm["l1_archive_bytes"]); ok {
		c.Context.L1ArchiveBytes = int(v)
	}
	if v, ok := asInt(cm["window_tokens"]); ok {
		c.Context.WindowTokens = int(v)
	}
	if v, ok := asString(cm["compaction_model"]); ok {
		c.Context.CompactionModel = v
	}
	if v, ok := asString(cm["compaction_timeout"]); ok {
		c.Context.CompactionTimeout = v
	}
	if v, ok := asInt(cm["template_ver"]); ok {
		c.Context.TemplateVer = int(v)
	}
	if v, ok := asInt(cm["system_prefix_budget_tokens"]); ok {
		c.Context.SystemPrefixBudget = int(v)
	}
	if v, ok := asInt(cm["cache_tail_n"]); ok {
		c.Context.CacheTailN = int(v)
	}
}

// ---- typed helpers for map[string]any from TOML/JSON ----

func asMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

func asString(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

func asBool(v any) (bool, bool) {
	b, ok := v.(bool)
	return b, ok
}

func asBoolPtr(v any) (*bool, bool) {
	b, ok := v.(bool)
	if !ok {
		return nil, false
	}
	return &b, true
}

func asInt(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	}
	return 0, false
}

func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	}
	return 0, false
}

func asStrings(v any) ([]string, bool) {
	if v == nil {
		return nil, false
	}
	arr, ok := v.([]any)
	if !ok {
		if ss, ok := v.([]string); ok {
			return ss, true
		}
		return nil, false
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out, true
}

func flatStrings(m map[string]any) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

func applyStringField(m map[string]any, key string, dst *string) {
	if v, ok := asString(m[key]); ok {
		*dst = v
	}
}

func applyBoolField(m map[string]any, key string, dst *bool) {
	if v, ok := asBool(m[key]); ok {
		*dst = v
	}
}
