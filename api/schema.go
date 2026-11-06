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
	scopes := map[string]string{
		"initialize": "none", "authenticate": "none", "authenticate/challenge": "none",
		"thread/list": "observe", "thread/read": "observe", "thread/search": "observe",
		"thread/attach": "observe", "thread/detach": "observe",
		"turn/compact": "chat",
		"config/read": "observe", "config/schema": "observe",
		"system/info": "observe", "system/doctor": "observe", "system/usage": "observe", "system/ping": "observe",
		"executor/list": "observe", "executor/run": "exec-proxy", "skill/list": "observe", "skill/read": "observe",
		"hook/list": "observe", "mcp/list": "observe", "mcp/status": "observe",
		"thread/create": "chat", "thread/fork": "chat", "thread/rename": "chat",
		"thread/archive": "chat", "thread/delete": "chat",
		"turn/start": "chat", "turn/steer": "chat", "turn/interrupt": "chat",
		"approval/respond": "chat", "approval/list": "chat", "approval/get": "chat",
		"elicit/respond": "chat", "elicit/list": "chat",
		"fs/list": "chat", "fs/stat": "chat", "fs/read": "chat",
		"blob/put": "chat", "blob/get": "chat",
		"memory/list": "chat", "memory/search": "chat", "memory/write": "chat",
		"memory/update": "chat", "memory/delete": "chat",
		"config/write": "admin", "provider/list": "observe", "provider/models": "observe",
		"provider/test": "admin", "provider/setSecret": "admin",
		"mcp/call": "admin", "mcp/restart": "admin", "mcp/oauthCallback": "none",
		"mcp/setEnabled": "admin",
		"mcp/app_call": "admin", "mcp/oauth_start": "admin", "mcp/oauth_refresh": "admin",
		"mcp/resource_list": "observe", "mcp/resource_read": "observe",
		"mcp/prompt_list": "observe", "mcp/prompt_get": "observe",
		"hook/test": "admin", "skill/enable": "admin",
		"device/list": "admin", "device/revoke": "admin", "device/pair": "none",
	}
	for _, m := range MethodWhitelist {
		sc := scopes[m]
		if sc == "" {
			sc = "chat"
		}
		methods[m] = map[string]any{"scope": sc}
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
