package api

import (
	"reflect"
	"strings"
)

// Schema returns the NMP JSON Schema document (Plan 01 §10). The Go structs in
// this package are the source of truth; cmd/schemagen writes api/schema.json.
//
//go:generate go run ../cmd/schemagen
func Schema() map[string]any {
	types := map[string]any{
		"Request":          schemaOf(reflect.TypeOf(Request{})),
		"Response":         schemaOf(reflect.TypeOf(Response{})),
		"ErrorData":        schemaOf(reflect.TypeOf(ErrorData{})),
		"InitializeParams": schemaOf(reflect.TypeOf(InitializeParams{})),
		"InitializeResult": schemaOf(reflect.TypeOf(InitializeResult{})),
		"Limits":           schemaOf(reflect.TypeOf(Limits{})),
		"Thread":           schemaOf(reflect.TypeOf(Thread{})),
		"Item":             schemaOf(reflect.TypeOf(Item{})),
		"AttachParams":     schemaOf(reflect.TypeOf(AttachParams{})),
		"AttachResult":     schemaOf(reflect.TypeOf(AttachResult{})),
		"SearchHit":        schemaOf(reflect.TypeOf(SearchHit{})),
	}
	methods := map[string]any{}
	for _, m := range MethodWhitelist {
		spec, _ := MethodSpecFor(m)
		entry := map[string]any{"scope": spec.Scope}
		if spec.AuthExempt {
			entry["auth_exempt"] = true
		}
		if spec.Sensitive {
			entry["sensitive"] = true
		}
		methods[m] = entry
	}
	return map[string]any{
		"$schema":    "https://json-schema.org/draft/2020-12/schema",
		"title":      "NMP",
		"protocol":   Protocol,
		"types":      types,
		"methods":    methods,
		"events":     EventWhitelist,
		"errorCodes": errorCodeTable(),
		"limits":     DefaultLimits(),
	}
}

func errorCodeTable() []map[string]any {
	return []map[string]any{
		{"code": CodeInternal, "kind": "internal", "retryable": true},
		{"code": CodeAuth, "kind": "auth", "retryable": false},
		{"code": CodeScope, "kind": "scope", "retryable": false},
		{"code": CodeNotFound, "kind": "not_found", "retryable": false},
		{"code": CodeConflict, "kind": "conflict", "retryable": false},
		{"code": CodeRateLimited, "kind": "rate_limited", "retryable": true},
		{"code": CodeProvider, "kind": "provider", "retryable": true},
		{"code": CodeInvalidConfig, "kind": "invalid_config", "retryable": false},
		{"code": CodeParse, "kind": "invalid_config", "retryable": false},
		{"code": CodeBadMethod, "kind": "invalid_config", "retryable": false},
		{"code": CodeBadParams, "kind": "invalid_config", "retryable": false},
	}
}

func schemaOf(t reflect.Type) map[string]any {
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
			tag := f.Tag.Get("json")
			if tag == "-" {
				continue
			}
			parts := strings.Split(tag, ",")
			name := parts[0]
			if name == "" {
				name = strings.ToLower(f.Name)
			}
			props[name] = schemaOf(f.Type)
			optional := strings.Contains(tag, "omitempty")
			if !optional {
				required = append(required, name)
			}
		}
		s := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			s["required"] = required
		}
		return s
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": schemaOf(t.Elem())}
	case reflect.Slice, reflect.Array:
		return map[string]any{"type": "array", "items": schemaOf(t.Elem())}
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
