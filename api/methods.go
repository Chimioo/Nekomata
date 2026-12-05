package api

// NMP method contract (Plan 01 §4).
//
// This table is the single source of truth for the wire surface: the method
// whitelist, per-method minimum scope, pre-auth exemptions, and the audit
// sensitivity flag all derive from it. gateway.requiredScope, authExempt and
// the schema generator must not keep their own copies — drift between those
// copies previously left remote `authenticate` scope-denied and made
// api/schema.json disagree with runtime authorization.

// Scope names are ordered strongest-last in gateway.rank.
const (
	ScopeNone      = "none"
	ScopeObserve   = "observe"
	ScopeChat      = "chat"
	ScopeAdmin     = "admin"
	ScopeExecProxy = "exec-proxy"
)

// MethodSpec describes one NMP request method.
type MethodSpec struct {
	Name  string
	Scope string
	// AuthExempt methods are reachable before authenticate on a remote
	// connection (Plan 01 §3.1). Scope is still checked separately.
	AuthExempt bool
	// Sensitive methods never carry their params into the audit log
	// (secrets, signatures, pairing codes, inline API keys).
	Sensitive bool
}

// methodSpecs is ordered by domain to keep the generated schema stable.
var methodSpecs = []MethodSpec{
	// handshake / auth
	{Name: "initialize", Scope: ScopeNone, AuthExempt: true},
	{Name: "authenticate/challenge", Scope: ScopeNone, AuthExempt: true},
	{Name: "authenticate", Scope: ScopeNone, AuthExempt: true, Sensitive: true},

	// thread
	{Name: "thread/create", Scope: ScopeChat},
	{Name: "thread/list", Scope: ScopeObserve},
	{Name: "thread/read", Scope: ScopeObserve},
	{Name: "thread/attach", Scope: ScopeObserve},
	{Name: "thread/detach", Scope: ScopeObserve},
	{Name: "thread/fork", Scope: ScopeChat},
	{Name: "thread/rename", Scope: ScopeChat},
	{Name: "thread/autotitle", Scope: ScopeChat},
	{Name: "thread/archive", Scope: ScopeChat},
	{Name: "thread/delete", Scope: ScopeChat},
	{Name: "thread/search", Scope: ScopeObserve},
	{Name: "thread/move", Scope: ScopeChat},

	// turn
	{Name: "turn/start", Scope: ScopeChat},
	{Name: "turn/interrupt", Scope: ScopeChat},
	{Name: "turn/steer", Scope: ScopeChat},
	{Name: "turn/compact", Scope: ScopeChat},

	// approvals / elicitation
	{Name: "approval/respond", Scope: ScopeChat},
	{Name: "approval/list", Scope: ScopeChat},
	{Name: "approval/get", Scope: ScopeChat},
	{Name: "elicit/respond", Scope: ScopeChat},
	{Name: "elicit/list", Scope: ScopeChat},

	// config
	{Name: "config/read", Scope: ScopeObserve},
	{Name: "config/write", Scope: ScopeAdmin, Sensitive: true},
	{Name: "config/schema", Scope: ScopeObserve},

	// provider
	{Name: "provider/list", Scope: ScopeObserve},
	{Name: "provider/models", Scope: ScopeObserve},
	{Name: "provider/test", Scope: ScopeAdmin},
	{Name: "provider/setSecret", Scope: ScopeAdmin, Sensitive: true},
	{Name: "provider/save", Scope: ScopeAdmin, Sensitive: true},
	{Name: "provider/delete", Scope: ScopeAdmin},
	{Name: "provider/fetchModels", Scope: ScopeAdmin, Sensitive: true},

	// mcp
	{Name: "mcp/list", Scope: ScopeObserve},
	{Name: "mcp/status", Scope: ScopeObserve},
	{Name: "mcp/tool_list", Scope: ScopeObserve},
	{Name: "mcp/call", Scope: ScopeAdmin},
	{Name: "mcp/restart", Scope: ScopeAdmin},
	{Name: "mcp/test", Scope: ScopeAdmin},
	{Name: "mcp/setEnabled", Scope: ScopeAdmin},
	{Name: "mcp/save", Scope: ScopeAdmin, Sensitive: true},
	{Name: "mcp/delete", Scope: ScopeAdmin},
	// mcp/app_call is the sandboxed page bridge. Plan 01 lists chat, but the
	// bridge can invoke host tools, so Core keeps the stricter admin scope.
	{Name: "mcp/app_call", Scope: ScopeAdmin},
	{Name: "mcp/oauth_start", Scope: ScopeAdmin},
	{Name: "mcp/oauth_refresh", Scope: ScopeAdmin},
	// Single-use code + rate limit; reachable before auth by design.
	{Name: "mcp/oauthCallback", Scope: ScopeNone, AuthExempt: true, Sensitive: true},
	{Name: "mcp/resource_list", Scope: ScopeObserve},
	{Name: "mcp/resource_read", Scope: ScopeObserve},
	{Name: "mcp/prompt_list", Scope: ScopeObserve},
	{Name: "mcp/prompt_get", Scope: ScopeObserve},

	// skill / hook
	{Name: "skill/list", Scope: ScopeObserve},
	{Name: "skill/read", Scope: ScopeObserve},
	{Name: "skill/save", Scope: ScopeAdmin},
	{Name: "skill/delete", Scope: ScopeAdmin},
	{Name: "skill/setEnabled", Scope: ScopeAdmin},
	{Name: "skill/reload", Scope: ScopeAdmin},
	{Name: "hook/list", Scope: ScopeObserve},
	{Name: "hook/test", Scope: ScopeAdmin},

	// memory
	{Name: "memory/list", Scope: ScopeChat},
	{Name: "memory/search", Scope: ScopeChat},
	{Name: "memory/write", Scope: ScopeChat},
	{Name: "memory/update", Scope: ScopeChat},
	{Name: "memory/delete", Scope: ScopeChat},

	// fs / blob. Plan 01 lists fs reads as observe, but workspace file reads
	// can exfiltrate arbitrary project content, so Core deliberately keeps
	// all fs/blob traffic at chat scope.
	{Name: "fs/list", Scope: ScopeChat},
	{Name: "fs/read", Scope: ScopeChat},
	{Name: "fs/write", Scope: ScopeChat},
	{Name: "blob/put", Scope: ScopeChat},
	{Name: "blob/get", Scope: ScopeChat},

	// workspace
	{Name: "workspace/list", Scope: ScopeObserve},
	{Name: "workspace/diff", Scope: ScopeObserve},
	{Name: "workspace/snapshots", Scope: ScopeObserve},
	{Name: "workspace/snapshot", Scope: ScopeChat},
	{Name: "workspace/compare", Scope: ScopeObserve},
	{Name: "workspace/rollback", Scope: ScopeChat},
	{Name: "workspace/baseline_reset", Scope: ScopeChat},
	{Name: "workspace/create", Scope: ScopeChat},
	// Registering an arbitrary host directory widens the FS roots.
	{Name: "workspace/add", Scope: ScopeAdmin},
	{Name: "workspace/remove", Scope: ScopeChat},

	// device
	{Name: "device/list", Scope: ScopeAdmin},
	{Name: "device/revoke", Scope: ScopeAdmin},
	{Name: "device/pair", Scope: ScopeNone, AuthExempt: true, Sensitive: true},
	{Name: "device/confirm", Scope: ScopeAdmin, Sensitive: true},

	// system
	{Name: "system/info", Scope: ScopeObserve, AuthExempt: true},
	{Name: "system/config", Scope: ScopeChat},
	{Name: "system/doctor", Scope: ScopeObserve},
	{Name: "system/usage", Scope: ScopeObserve},
	{Name: "system/requests", Scope: ScopeObserve},
	{Name: "system/ping", Scope: ScopeObserve},

	// executor
	{Name: "executor/list", Scope: ScopeObserve},
	{Name: "executor/run", Scope: ScopeExecProxy},
}

var methodSpecIndex = func() map[string]MethodSpec {
	m := make(map[string]MethodSpec, len(methodSpecs))
	for _, spec := range methodSpecs {
		m[spec.Name] = spec
	}
	return m
}()

// MethodWhitelist is the frozen NMP request surface (derived from methodSpecs).
var MethodWhitelist = func() []string {
	names := make([]string, 0, len(methodSpecs))
	for _, spec := range methodSpecs {
		names = append(names, spec.Name)
	}
	return names
}()

// MethodSpecFor returns the contract entry for name.
func MethodSpecFor(name string) (MethodSpec, bool) {
	spec, ok := methodSpecIndex[name]
	return spec, ok
}

// MethodScope returns the minimum scope for name. Unknown methods keep the
// historical deny-side default (chat); they still fail with -32601 in dispatch.
func MethodScope(name string) string {
	if spec, ok := methodSpecIndex[name]; ok {
		return spec.Scope
	}
	return ScopeChat
}

// IsAuthExempt reports whether name is reachable before authenticate.
func IsAuthExempt(name string) bool {
	spec, ok := methodSpecIndex[name]
	return ok && spec.AuthExempt
}

// IsSensitiveMethod reports whether audit logging must omit params for name.
func IsSensitiveMethod(name string) bool {
	spec, ok := methodSpecIndex[name]
	return ok && spec.Sensitive
}
