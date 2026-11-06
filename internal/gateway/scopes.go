package gateway

import "strings"

// Scope is the device capability (Plan 14 S1, matrix in 01 S4).
type Scope string

const (
	ScopeNone      Scope = "none"
	ScopeObserve   Scope = "observe"
	ScopeChat      Scope = "chat"
	ScopeAdmin     Scope = "admin"
	ScopeExecProxy Scope = "exec-proxy"
)

// rank orders scopes for minimum-scope checks.
func rank(s Scope) int {
	switch s {
	case ScopeAdmin:
		return 4
	case ScopeChat:
		return 3
	case ScopeExecProxy:
		return 2
	case ScopeObserve:
		return 1
	}
	return 0
}

// requiredScope returns the minimum scope for an NMP method.
// device/pair and mcp/oauthCallback are none-exempt (single-use code + rate limit).
func requiredScope(method string) Scope {
	switch {
	case method == "device/pair" || method == "mcp/oauthCallback":
		return ScopeNone
	case method == "executor/list":
		// Discovery without execution (Plan 01 § wire table).
		return ScopeObserve
	case strings.HasPrefix(method, "executor/"):
		return ScopeExecProxy
	case strings.HasPrefix(method, "thread/") && (strings.HasSuffix(method, "/list") || strings.HasSuffix(method, "/read") || strings.HasSuffix(method, "/search") || strings.HasSuffix(method, "/attach") || strings.HasSuffix(method, "/detach")):
		return ScopeObserve
	case method == "config/read" || method == "config/schema" || method == "system/info" || method == "system/doctor" || method == "system/usage" || method == "system/requests" || method == "skill/list" || method == "skill/read" || method == "hook/list" || method == "mcp/list" || method == "mcp/status" || method == "mcp/resource_list" || method == "mcp/resource_read" || method == "mcp/prompt_list" || method == "mcp/prompt_get":
		return ScopeObserve
	case strings.HasPrefix(method, "turn/") || method == "approval/respond" || strings.HasPrefix(method, "fs/") || strings.HasPrefix(method, "blob/") || strings.HasPrefix(method, "memory/write") || strings.HasPrefix(method, "memory/search") || method == "skill/read":
		return ScopeChat
	case method == "config/write" || strings.HasPrefix(method, "provider/") || method == "mcp/call" || strings.HasPrefix(method, "mcp/") || method == "hook/test" || method == "skill/enable" || strings.HasPrefix(method, "device/") || method == "memory/clear":
		return ScopeAdmin
	}
	// Default deny-side: unknown methods need at least chat; unknown method
	// itself still returns -32601 after the scope check.
	return ScopeChat
}

// authorize reports whether scope may call method.
// Admin implies everything; exec-proxy is exclusive to executor/*.
func authorize(have Scope, method string) bool {
	need := requiredScope(method)
	if have == ScopeAdmin {
		return true
	}
	if strings.HasPrefix(method, "executor/") {
		return have == ScopeExecProxy
	}
	if have == ScopeExecProxy {
		return false
	}
	return rank(have) >= rank(need)
}
