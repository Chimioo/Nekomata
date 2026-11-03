package config

// Minimal TOML subset decoder (stdlib-only, M0 offline).
// Supports: [table], [table.sub], key = "str" | 'lit' | int | float | bool | ["a","b"],
// comments with #, dotted keys (a.b.c = v). Enough for Nekomata config files.
// Full BurntSushi/toml replaces this when network is available (same Validate/Merge).

import (
	"fmt"
	"strconv"
	"strings"
)

func decodeTOML(data string) (map[string]any, error) {
	root := map[string]any{}
	cur := root
	curPath := []string{}
	setPath := func(path []string) {
		cur = root
		for _, p := range path {
			m, ok := cur[p].(map[string]any)
			if !ok {
				m = map[string]any{}
				cur[p] = m
			}
			cur = m
		}
	}
	lines := strings.Split(data, "\n")
	for ln, raw := range lines {
		line := strings.TrimSpace(stripComment(raw))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			name := strings.TrimSpace(line[1 : len(line)-1])
			if name == "" {
				return nil, fmt.Errorf("line %d: empty table", ln+1)
			}
			curPath = strings.Split(name, ".")
			setPath(curPath)
			continue
		}
		eq := strings.Index(line, "=")
		if eq < 0 {
			return nil, fmt.Errorf("line %d: expected =", ln+1)
		}
		key := strings.TrimSpace(line[:eq])
		valStr := strings.TrimSpace(line[eq+1:])
		v, err := parseValue(valStr)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", ln+1, err)
		}
		// dotted key support
		parts := strings.Split(key, ".")
		target := cur
		for _, p := range parts[:len(parts)-1] {
			p = strings.TrimSpace(p)
			m, ok := target[p].(map[string]any)
			if !ok {
				m = map[string]any{}
				target[p] = m
			}
			target = m
		}
		target[strings.TrimSpace(parts[len(parts)-1])] = v
	}
	return root, nil
}

func stripComment(s string) string {
	inStr := false
	var q rune
	for i, r := range s {
		if inStr {
			if r == q {
				inStr = false
			}
			continue
		}
		if r == '"' || r == '\'' {
			inStr = true
			q = r
			continue
		}
		if r == '#' {
			return s[:i]
		}
	}
	return s
}

func parseValue(s string) (any, error) {
	if s == "" {
		return nil, fmt.Errorf("empty value")
	}
	if strings.HasPrefix(s, "[") {
		inner := strings.TrimSpace(s[1 : len(s)-1])
		if inner == "" {
			return []any{}, nil
		}
		parts := splitTop(inner, ',')
		out := make([]any, 0, len(parts))
		for _, p := range parts {
			v, err := parseValue(strings.TrimSpace(p))
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		u, err := strconv.Unquote(s)
		if err != nil {
			return s[1 : len(s)-1], nil
		}
		return u, nil
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return s[1 : len(s)-1], nil
	}
	switch strings.ToLower(s) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return i, nil
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f, nil
	}
	return nil, fmt.Errorf("cannot parse value: %s", s)
}

func splitTop(s string, sep rune) []string {
	var out []string
	depth := 0
	inStr := false
	var q rune
	start := 0
	for i, r := range s {
		if inStr {
			if r == q {
				inStr = false
			}
			continue
		}
		switch r {
		case '"', '\'':
			inStr = true
			q = r
		case '[':
			depth++
		case ']':
			depth--
		default:
			if r == sep && depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, s[start:])
	return out
}

