package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"nekomata/internal/errx"
)

// WritePatch merges patch into the TOML file at path (creating parents).
// Existing files are preserved for keys not present in the patch.
func WritePatch(path string, patch map[string]any) error {
	if path == "" {
		return errx.InvalidConfig("config path required")
	}
	cur := map[string]any{}
	if b, err := os.ReadFile(path); err == nil {
		m, derr := decodeTOML(string(b))
		if derr != nil {
			return errx.InvalidConfig("existing config invalid: " + derr.Error())
		}
		cur = m
	} else if !os.IsNotExist(err) {
		return errx.Wrap(errx.KindInternal, "read config", err)
	}
	merged := mergeLayerMaps(cur, patch)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return errx.Wrap(errx.KindInternal, "mkdir config", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(encodeTOML(merged)), 0600); err != nil {
		return errx.Wrap(errx.KindInternal, "write config", err)
	}
	return os.Rename(tmp, path)
}

// WriteProvider replaces one provider table (providers.<id>) in the TOML file
// at path, preserving every other section. Unlike WritePatch (deep-merge),
// the provider entry — including its models map — is fully replaced so model
// deletions from the UI take effect. The map must already use snake_case
// TOML keys (api_type, base_url, ...); it is validated on next Reload.
func WriteProvider(path, id string, provider map[string]any) error {
	if path == "" {
		return errx.InvalidConfig("config path required")
	}
	if id == "" {
		return errx.InvalidConfig("provider id required")
	}
	cur := map[string]any{}
	if b, err := os.ReadFile(path); err == nil {
		m, derr := decodeTOML(string(b))
		if derr != nil {
			return errx.InvalidConfig("existing config invalid: " + derr.Error())
		}
		cur = m
	} else if !os.IsNotExist(err) {
		return errx.Wrap(errx.KindInternal, "read config", err)
	}
	provs, _ := cur["providers"].(map[string]any)
	if provs == nil {
		provs = map[string]any{}
	}
	provs[id] = provider
	cur["providers"] = provs
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return errx.Wrap(errx.KindInternal, "mkdir config", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(encodeTOML(cur)), 0600); err != nil {
		return errx.Wrap(errx.KindInternal, "write config", err)
	}
	return os.Rename(tmp, path)
}

// DeleteProvider removes providers.<id> from the TOML file at path.
// Missing files or ids are not errors (idempotent delete for the UI).
func DeleteProvider(path, id string) error {
	if path == "" {
		return errx.InvalidConfig("config path required")
	}
	if id == "" {
		return errx.InvalidConfig("provider id required")
	}
	cur := map[string]any{}
	if b, err := os.ReadFile(path); err == nil {
		m, derr := decodeTOML(string(b))
		if derr != nil {
			return errx.InvalidConfig("existing config invalid: " + derr.Error())
		}
		cur = m
	} else if os.IsNotExist(err) {
		return nil
	} else {
		return errx.Wrap(errx.KindInternal, "read config", err)
	}
	provs, _ := cur["providers"].(map[string]any)
	if provs == nil {
		return nil
	}
	if _, ok := provs[id]; !ok {
		return nil
	}
	delete(provs, id)
	cur["providers"] = provs
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(encodeTOML(cur)), 0600); err != nil {
		return errx.Wrap(errx.KindInternal, "write config", err)
	}
	return os.Rename(tmp, path)
}

// WriteMCPServer replaces one MCP server table (mcp.servers.<id>) in the TOML
// file at path, preserving every other section.
func WriteMCPServer(path, id string, server map[string]any) error {
	if path == "" {
		return errx.InvalidConfig("config path required")
	}
	if id == "" {
		return errx.InvalidConfig("mcp server id required")
	}
	cur := map[string]any{}
	if b, err := os.ReadFile(path); err == nil {
		m, derr := decodeTOML(string(b))
		if derr != nil {
			return errx.InvalidConfig("existing config invalid: " + derr.Error())
		}
		cur = m
	} else if !os.IsNotExist(err) {
		return errx.Wrap(errx.KindInternal, "read config", err)
	}
	mcpMap, _ := cur["mcp"].(map[string]any)
	if mcpMap == nil {
		mcpMap = map[string]any{}
	}
	servers, _ := mcpMap["servers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	servers[id] = server
	mcpMap["servers"] = servers
	cur["mcp"] = mcpMap
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return errx.Wrap(errx.KindInternal, "mkdir config", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(encodeTOML(cur)), 0600); err != nil {
		return errx.Wrap(errx.KindInternal, "write config", err)
	}
	return os.Rename(tmp, path)
}

// DeleteMCPServer removes mcp.servers.<id> from the TOML file at path.
func DeleteMCPServer(path, id string) error {
	if path == "" {
		return errx.InvalidConfig("config path required")
	}
	if id == "" {
		return errx.InvalidConfig("mcp server id required")
	}
	cur := map[string]any{}
	if b, err := os.ReadFile(path); err == nil {
		m, derr := decodeTOML(string(b))
		if derr != nil {
			return errx.InvalidConfig("existing config invalid: " + derr.Error())
		}
		cur = m
	} else if os.IsNotExist(err) {
		return nil
	} else {
		return errx.Wrap(errx.KindInternal, "read config", err)
	}
	mcpMap, _ := cur["mcp"].(map[string]any)
	if mcpMap == nil {
		return nil
	}
	servers, _ := mcpMap["servers"].(map[string]any)
	if servers == nil {
		return nil
	}
	if _, ok := servers[id]; !ok {
		return nil
	}
	delete(servers, id)
	mcpMap["servers"] = servers
	cur["mcp"] = mcpMap
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(encodeTOML(cur)), 0600); err != nil {
		return errx.Wrap(errx.KindInternal, "write config", err)
	}
	return os.Rename(tmp, path)
}

// mergeLayerMaps deep-merges patch onto base; *_append appends lists.
func mergeLayerMaps(base, patch map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range patch {
		if strings.HasSuffix(k, "_append") {
			baseKey := strings.TrimSuffix(k, "_append")
			out[baseKey] = appendAny(asAnySlice(out[baseKey]), asAnySlice(v))
			continue
		}
		if bm, ok := out[k].(map[string]any); ok {
			if pm, ok2 := v.(map[string]any); ok2 {
				out[k] = mergeLayerMaps(bm, pm)
				continue
			}
		}
		out[k] = v
	}
	return out
}

func asAnySlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func appendAny(a, b []any) []any {
	out := append([]any{}, a...)
	return append(out, b...)
}

// encodeTOML renders a config map. Scalars and scalar arrays first, then
// tables, then arrays of tables ([[name]]).
func encodeTOML(m map[string]any) string {
	var b strings.Builder
	encodeTable(&b, nil, m)
	return b.String()
}

func encodeTable(b *strings.Builder, path []string, m map[string]any) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := m[k]
		switch tv := v.(type) {
		case map[string]any:
			continue
		case []any:
			if len(tv) > 0 {
				if _, ok := tv[0].(map[string]any); ok {
					continue
				}
			}
		}
		fmt.Fprintf(b, "%s = %s\n", k, encodeValue(v))
	}
	for _, k := range keys {
		tv, ok := m[k].(map[string]any)
		if !ok {
			continue
		}
		b.WriteByte('\n')
		full := append(append([]string{}, path...), k)
		fmt.Fprintf(b, "[%s]\n", strings.Join(full, "."))
		encodeTable(b, full, tv)
	}
	for _, k := range keys {
		arr, ok := m[k].([]any)
		if !ok || len(arr) == 0 {
			continue
		}
		first, ok := arr[0].(map[string]any)
		if !ok {
			continue
		}
		full := append(append([]string{}, path...), k)
		for _, item := range arr {
			sub, ok := item.(map[string]any)
			if !ok {
				continue
			}
			b.WriteByte('\n')
			fmt.Fprintf(b, "[[%s]]\n", strings.Join(full, "."))
			encodeTable(b, full, sub)
		}
		_ = first
	}
}

func encodeValue(v any) string {
	switch tv := v.(type) {
	case nil:
		return `""`
	case string:
		return strconv.Quote(tv)
	case bool:
		return strconv.FormatBool(tv)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case float64:
		return strconv.FormatFloat(tv, 'g', -1, 64)
	case []any:
		parts := make([]string, 0, len(tv))
		for _, x := range tv {
			parts = append(parts, encodeValue(x))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case map[string]any:
		var parts []string
		keys := make([]string, 0, len(tv))
		for k := range tv {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			parts = append(parts, strconv.Quote(k)+" = "+encodeValue(tv[k]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	default:
		return strconv.Quote(fmt.Sprint(tv))
	}
}

// Schema renders a JSON Schema for Config (used by config/schema, Plan 04 §7).
func Schema() map[string]any {
	return schemaFor(reflect.TypeOf(Config{}))
}

func schemaFor(t reflect.Type) map[string]any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Struct:
		props := map[string]any{}
		var required []string
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if f.PkgPath != "" {
				continue
			}
			name := f.Tag.Get("json")
			if i := strings.Index(name, ","); i >= 0 {
				name = name[:i]
			}
			if name == "" || name == "-" {
				name = strings.ToLower(f.Name)
			}
			props[name] = schemaFor(f.Type)
			if !strings.HasSuffix(f.Tag.Get("json"), ",omitempty") {
				required = append(required, name)
			}
		}
		s := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			s["required"] = required
		}
		return s
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": schemaFor(t.Elem())}
	case reflect.Slice, reflect.Array:
		return map[string]any{"type": "array", "items": schemaFor(t.Elem())}
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Interface:
		return map[string]any{}
	}
	return map[string]any{}
}
