package snapshot

import (
	"os"
	"path/filepath"
	"strings"
)

var defaultIgnoredDirs = map[string]bool{
	".git":         true,
	".nekomata":    true,
	"node_modules": true,
	".gocache":     true,
	".gomodcache":  true,
	".gopath":      true,
	".pubcache":    true,
	".dart_tool":   true,
	".tmp":         true,
	"__pycache__":  true,
	".venv":        true,
	"venv":         true,
	".idea":        true,
	".vscode":      true,
}

type ignoreRule struct {
	pattern string
	dirOnly bool
	negate  bool
	hasSep  bool
}

// ignoreMatcher filters workspace paths using built-in Nekomata/build exclusions
// plus lightweight .gitignore pattern matching (pure Go, no git subprocess).
type ignoreMatcher struct {
	rules []ignoreRule
}

func loadIgnoreMatcher(root string) *ignoreMatcher {
	m := &ignoreMatcher{}
	raw, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil {
		return m
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		r := ignoreRule{}
		if strings.HasPrefix(line, "!") {
			r.negate = true
			line = line[1:]
		}
		if strings.HasSuffix(line, "/") {
			r.dirOnly = true
			line = strings.TrimSuffix(line, "/")
		}
		line = strings.TrimPrefix(line, "/")
		if line == "" {
			continue
		}
		r.hasSep = strings.Contains(line, "/")
		r.pattern = line
		m.rules = append(m.rules, r)
	}
	return m
}

func (m *ignoreMatcher) match(relSlash string, isDir bool) bool {
	if relSlash == "" || relSlash == "." {
		return false
	}
	base := relSlash
	if idx := strings.LastIndexByte(relSlash, '/'); idx >= 0 {
		base = relSlash[idx+1:]
	}
	if isDir && defaultIgnoredDirs[base] {
		return true
	}
	// Never track .nekomata or .git internals even if negated.
	if relSlash == ".git" || strings.HasPrefix(relSlash, ".git/") ||
		relSlash == ".nekomata" || strings.HasPrefix(relSlash, ".nekomata/") {
		return true
	}
	if m == nil || len(m.rules) == 0 {
		return false
	}
	ignored := false
	for _, r := range m.rules {
		if r.dirOnly && !isDir {
			continue
		}
		if matchGitPattern(r.pattern, r.hasSep, relSlash, base) {
			ignored = !r.negate
		}
	}
	return ignored
}

func matchGitPattern(pattern string, hasSep bool, relSlash, base string) bool {
	if !hasSep {
		ok, _ := filepath.Match(pattern, base)
		return ok
	}
	if strings.HasPrefix(pattern, "**/") {
		sub := strings.TrimPrefix(pattern, "**/")
		if ok, _ := filepath.Match(sub, base); ok {
			return true
		}
		ok, _ := filepath.Match(sub, relSlash)
		return ok
	}
	if strings.HasSuffix(pattern, "/**") {
		prefix := strings.TrimSuffix(pattern, "/**")
		return relSlash == prefix || strings.HasPrefix(relSlash, prefix+"/")
	}
	ok, _ := filepath.Match(pattern, relSlash)
	return ok
}
