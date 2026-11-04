package config

// Minimal TOML subset decoder (stdlib-only). Supports the shapes used by
// Nekomata config files (Plan 04): [table], [table.sub], [[array.of.tables]],
// dotted keys, strings, ints, floats, bools, arrays, and inline tables.
// Values are returned as map[string]any with int64/float64/bool/string/[]any
// /map[string]any types.

import (
	"fmt"
	"strconv"
	"strings"
)

func decodeTOML(data string) (map[string]any, error) {
	root := map[string]any{}
	cur := root
	lines := strings.Split(data, "\n")
	for ln, raw := range lines {
		line := strings.TrimSpace(stripComment(raw))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[[") {
			if !strings.HasSuffix(line, "]]") {
				return nil, fmt.Errorf("line %d: bad array table", ln+1)
			}
			path := strings.TrimSpace(line[2 : len(line)-2])
			if path == "" {
				return nil, fmt.Errorf("line %d: empty array table", ln+1)
			}
			m, err := appendArrayTable(root, strings.Split(path, "."))
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", ln+1, err)
			}
			cur = m
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			path := strings.TrimSpace(line[1 : len(line)-1])
			if path == "" {
				return nil, fmt.Errorf("line %d: empty table", ln+1)
			}
			m, err := setTable(root, strings.Split(path, "."))
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", ln+1, err)
			}
			cur = m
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
		target := cur
		parts := splitDottedKey(key)
		for _, p := range parts[:len(parts)-1] {
			m, ok := target[p].(map[string]any)
			if !ok {
				m = map[string]any{}
				target[p] = m
			}
			target = m
		}
		target[parts[len(parts)-1]] = v
	}
	return root, nil
}

func splitDottedKey(key string) []string {
	var out []string
	var b strings.Builder
	inStr := false
	var q rune
	for _, r := range key {
		if inStr {
			if r == q {
				inStr = false
			}
			b.WriteRune(r)
			continue
		}
		if r == '"' || r == '\'' {
			inStr = true
			q = r
			b.WriteRune(r)
			continue
		}
		if r == '.' {
			out = append(out, strings.TrimSpace(b.String()))
			b.Reset()
			continue
		}
		b.WriteRune(r)
	}
	out = append(out, strings.TrimSpace(b.String()))
	for i := range out {
		out[i] = strings.Trim(out[i], "\"'")
	}
	return out
}

func setTable(root map[string]any, path []string) (map[string]any, error) {
	cur := root
	for _, p := range path {
		p = strings.TrimSpace(strings.Trim(p, "\"'"))
		if p == "" {
			return nil, fmt.Errorf("empty table path segment")
		}
		v, ok := cur[p]
		if !ok {
			m := map[string]any{}
			cur[p] = m
			cur = m
			continue
		}
		switch t := v.(type) {
		case map[string]any:
			cur = t
		case []any:
			if len(t) == 0 {
				return nil, fmt.Errorf("empty array table %q", p)
			}
			m, ok := t[len(t)-1].(map[string]any)
			if !ok {
				return nil, fmt.Errorf("array element is not a table: %q", p)
			}
			cur = m
		default:
			return nil, fmt.Errorf("table conflicts with scalar: %q", p)
		}
	}
	return cur, nil
}

func appendArrayTable(root map[string]any, path []string) (map[string]any, error) {
	if len(path) == 0 {
		return nil, fmt.Errorf("empty path")
	}
	cur := root
	for _, p := range path[:len(path)-1] {
		p = strings.TrimSpace(strings.Trim(p, "\"'"))
		v, ok := cur[p]
		if !ok {
			m := map[string]any{}
			cur[p] = m
			cur = m
			continue
		}
		switch t := v.(type) {
		case map[string]any:
			cur = t
		case []any:
			if len(t) == 0 {
				return nil, fmt.Errorf("empty array table %q", p)
			}
			m, ok := t[len(t)-1].(map[string]any)
			if !ok {
				return nil, fmt.Errorf("array element is not a table: %q", p)
			}
			cur = m
		default:
			return nil, fmt.Errorf("table conflicts with scalar: %q", p)
		}
	}
	leaf := strings.TrimSpace(strings.Trim(path[len(path)-1], "\"'"))
	entry := map[string]any{}
	arr, _ := cur[leaf].([]any)
	cur[leaf] = append(arr, entry)
	return entry, nil
}

func stripComment(s string) string {
	inStr := false
	var q rune
	escaped := false
	for i, r := range s {
		if inStr {
			if escaped {
				escaped = false
				continue
			}
			if r == '\\' && q == '"' {
				escaped = true
				continue
			}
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
		if !strings.HasSuffix(s, "]") {
			return nil, fmt.Errorf("unterminated array")
		}
		inner := strings.TrimSpace(s[1 : len(s)-1])
		if inner == "" {
			return []any{}, nil
		}
		parts := splitTop(inner, ',')
		out := make([]any, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			v, err := parseValue(p)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	}
	if strings.HasPrefix(s, "{") {
		if !strings.HasSuffix(s, "}") {
			return nil, fmt.Errorf("unterminated inline table")
		}
		inner := strings.TrimSpace(s[1 : len(s)-1])
		m := map[string]any{}
		if inner == "" {
			return m, nil
		}
		for _, p := range splitTop(inner, ',') {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			eq := strings.Index(p, "=")
			if eq < 0 {
				return nil, fmt.Errorf("bad inline table entry: %s", p)
			}
			k := strings.TrimSpace(p[:eq])
			k = strings.Trim(k, "\"'")
			v, err := parseValue(strings.TrimSpace(p[eq+1:]))
			if err != nil {
				return nil, err
			}
			m[k] = v
		}
		return m, nil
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
	clean := strings.ReplaceAll(s, "_", "")
	if i, err := strconv.ParseInt(clean, 10, 64); err == nil {
		return i, nil
	}
	if f, err := strconv.ParseFloat(clean, 64); err == nil {
		return f, nil
	}
	return nil, fmt.Errorf("cannot parse value: %s", s)
}

func splitTop(s string, sep rune) []string {
	var out []string
	depth := 0
	inStr := false
	var q rune
	escaped := false
	start := 0
	for i, r := range s {
		if inStr {
			if escaped {
				escaped = false
				continue
			}
			if r == '\\' && q == '"' {
				escaped = true
				continue
			}
			if r == q {
				inStr = false
			}
			continue
		}
		switch r {
		case '"', '\'':
			inStr = true
			q = r
		case '[', '{':
			depth++
		case ']', '}':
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
