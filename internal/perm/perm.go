package perm

import (
	"path/filepath"
	"strings"
)

// Rule is one allow/ask/deny list (Plan 13 S4).
type Rule struct {
	Allow []string
	Ask   []string
	Deny  []string
}

type Decision struct {
	Verdict string // allow|deny|ask
	Reason  string
	Risk    string // low|med|high
}

// matchPattern supports: exact tool, tool(args glob), path glob (doublestar-ish).
func matchPattern(pattern, tool, input string) bool {
	if pattern == tool {
		return true
	}
	// tool(prefix*) form: shell(git status*)
	if i := strings.Index(pattern, "("); i >= 0 && strings.HasSuffix(pattern, ")") {
		name := pattern[:i]
		inner := pattern[i+1 : len(pattern)-1]
		if name != tool {
			return false
		}
		ok, _ := filepath.Match(inner, input)
		if ok {
			return true
		}
		// prefix fallback
		if strings.HasSuffix(inner, "*") && strings.HasPrefix(input, strings.TrimSuffix(inner, "*")) {
			return true
		}
		return false
	}
	// path glob against input
	ok, _ := filepath.Match(pattern, input)
	if ok {
		return true
	}
	if strings.Contains(input, pattern) {
		return true
	}
	return globStar(pattern, input)
}

// minimal ** support: split on ** and require ordered containment
func globStar(pattern, s string) bool {
	if !strings.Contains(pattern, "**") && !strings.Contains(pattern, "*") {
		return false
	}
	parts := strings.Split(pattern, "**")
	idx := 0
	for i, p := range parts {
		p = strings.ReplaceAll(p, "*", "")
		if p == "" {
			continue
		}
		pos := strings.Index(s[idx:], p)
		if pos < 0 {
			return false
		}
		idx += pos + len(p)
		if i == 0 && !strings.HasPrefix(pattern, "*") && !strings.HasPrefix(pattern, "**") {
			if pos != 0 && !strings.HasPrefix(s, p) {
				// allow anywhere for simplicity in M1
			}
		}
	}
	return true
}

// Decide applies deny > ask > allow over appended rule layers (Plan 13 S4).
// Hook allow can never exceed Perm ask: callers enforce by capping.
func Decide(tool, input string, rules []Rule, mode string) Decision {
	for _, r := range rules {
		for _, p := range r.Deny {
			if matchPattern(p, tool, input) {
				return Decision{"deny", "deny rule: " + p, "high"}
			}
		}
	}
	for _, r := range rules {
		for _, p := range r.Ask {
			if matchPattern(p, tool, input) {
				return Decision{"ask", "ask rule: " + p, "med"}
			}
		}
	}
	for _, r := range rules {
		for _, p := range r.Allow {
			if matchPattern(p, tool, input) || p == "read" && tool == "read" {
				return Decision{"allow", "allow rule: " + p, "low"}
			}
		}
	}
	switch mode {
	case "readonly":
		if tool == "read" || tool == "glob" || tool == "grep" {
			return Decision{"allow", "readonly: read-only tool", "low"}
		}
		return Decision{"deny", "readonly mode", "med"}
	case "ask":
		return Decision{"ask", "default ask", "med"}
	case "auto-edit":
		if tool == "read" || tool == "glob" || tool == "grep" || tool == "edit" || tool == "write" {
			return Decision{"allow", "auto-edit: workspace edit", "low"}
		}
		return Decision{"ask", "auto-edit: command needs ask", "med"}
	case "auto":
		return Decision{"allow", "auto mode (sandbox enforced)", "low"}
	case "yolo":
		return Decision{"allow", "yolo (audited)", "high"}
	}
	return Decision{"ask", "default", "med"}
}

// CapHook enforces: Hook allow <= Perm ask (Plan 13 S4).
func CapHook(hook, perm Decision) Decision {
	if hook.Verdict == "allow" && perm.Verdict == "ask" {
		hook.Verdict = "ask"
		hook.Reason += " (capped to ask)"
	}
	if hook.Verdict == "allow" && perm.Verdict == "deny" {
		return perm
	}
	return hook
}
