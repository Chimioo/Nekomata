package gateway

import (
	"strings"

	"nekomata/api"
)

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
//
// The contract lives in api/methods.go; this wrapper only translates the
// wire-level scope name into the gateway's typed Scope. Keeping a second
// prefix/suffix switch here is what previously made remote authenticate
// scope-denied while api/schema.json claimed "none".
func requiredScope(method string) Scope {
	return Scope(api.MethodScope(method))
}

// authorize reports whether scope may call method.
// Admin implies everything; exec-proxy is exclusive to executor/*; methods
// marked AuthExempt (initialize/system/info/device/pair/...) are reachable
// with no scope yet (Plan 01 §3.1).
func authorize(have Scope, method string) bool {
	need := requiredScope(method)
	if have == ScopeAdmin {
		return true
	}
	if have == ScopeNone && api.IsAuthExempt(method) {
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
