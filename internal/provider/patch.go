package provider

import (
	"strconv"
	"strings"
)

// ApplyOps applies RFC6902 JSON Patch operations to a decoded JSON object.
// Supported: add, remove, replace, move, copy, test. Paths use JSON Pointer.
func ApplyOps(doc map[string]any, ops []BodyOp) map[string]any {
	var root any = doc
	for _, op := range ops {
		parts := pointerParts(op.Path)
		switch op.Op {
		case "add":
			root = setAt(root, parts, op.Value, true)
		case "remove":
			root = removeAt(root, parts)
		case "replace":
			root = setAt(root, parts, op.Value, false)
		case "test":
			// mismatch is reported by config validation, not applied here
		case "move", "copy":
			v, ok := getAt(root, pointerParts(op.From))
			if !ok {
				continue
			}
			if op.Op == "move" {
				root = removeAt(root, pointerParts(op.From))
			}
			root = setAt(root, parts, v, true)
		}
	}
	if m, ok := root.(map[string]any); ok {
		return m
	}
	return doc
}

func pointerParts(path string) []string {
	path = strings.TrimPrefix(path, "/")
	if path == "" {
		return nil
	}
	parts := strings.Split(path, "/")
	for i, p := range parts {
		p = strings.ReplaceAll(p, "~1", "/")
		p = strings.ReplaceAll(p, "~0", "~")
		parts[i] = p
	}
	return parts
}

func getAt(node any, parts []string) (any, bool) {
	cur := node
	for _, p := range parts {
		switch n := cur.(type) {
		case map[string]any:
			v, ok := n[p]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			i, err := strconv.Atoi(p)
			if err != nil || i < 0 || i >= len(n) {
				return nil, false
			}
			cur = n[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

// setAt returns the (possibly replaced) node with the value written at path.
func setAt(node any, parts []string, val any, insert bool) any {
	if len(parts) == 0 {
		return val
	}
	key := parts[0]
	rest := parts[1:]
	switch n := node.(type) {
	case map[string]any:
		if len(rest) == 0 {
			if !insert {
				if _, ok := n[key]; !ok {
					return n
				}
			}
			n[key] = val
			return n
		}
		child, ok := n[key]
		if !ok {
			if !insert {
				return n
			}
			child = map[string]any{}
		}
		n[key] = setAt(child, rest, val, insert)
		return n
	case []any:
		i, err := strconv.Atoi(key)
		if err != nil {
			return n
		}
		if len(rest) == 0 {
			if insert {
				if i < 0 || i > len(n) {
					return n
				}
				out := make([]any, 0, len(n)+1)
				out = append(out, n[:i]...)
				out = append(out, val)
				out = append(out, n[i:]...)
				return out
			}
			if i < 0 || i >= len(n) {
				return n
			}
			n[i] = val
			return n
		}
		if i < 0 || i >= len(n) {
			return n
		}
		n[i] = setAt(n[i], rest, val, insert)
		return n
	}
	return node
}

func removeAt(node any, parts []string) any {
	if len(parts) == 0 {
		return nil
	}
	key := parts[0]
	rest := parts[1:]
	switch n := node.(type) {
	case map[string]any:
		if len(rest) == 0 {
			delete(n, key)
			return n
		}
		if child, ok := n[key]; ok {
			n[key] = removeAt(child, rest)
		}
		return n
	case []any:
		i, err := strconv.Atoi(key)
		if err != nil || i < 0 || i >= len(n) {
			return n
		}
		if len(rest) == 0 {
			return append(append([]any{}, n[:i]...), n[i+1:]...)
		}
		n[i] = removeAt(n[i], rest)
		return n
	}
	return node
}
