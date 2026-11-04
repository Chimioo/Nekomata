package provider

import (
	"encoding/json"
	"strings"
	"testing"
)

// FuzzApplyOps (Plan 17 §5: body merge-patch fuzz): arbitrary JSON documents
// and op lists must never panic the patch engine and must always yield a
// usable object for the HTTP adapters.
func FuzzApplyOps(f *testing.F) {
	seeds := [][2]string{
		{`{"a":1}`, `[{"op":"replace","path":"/a","value":2}]`},
		{`{"a":{"b":[1,2,3]}}`, `[{"op":"remove","path":"/a/b/1"}]`},
		{`{}`, `[{"op":"add","path":"/x/y","value":{"z":[]}}]`},
		{`{"a":1}`, `[{"op":"move","from":"/a","path":"/b"}]`},
		{`{"a":1}`, `[{"op":"copy","from":"/a","path":"/b"}]`},
		{`{"a":1}`, `[{"op":"test","path":"/a","value":1}]`},
		{`not json`, `also not json`},
		{`[1,2,3]`, `[{"op":"add","path":"/-/x","value":null}]`},
		{`{"a":1}`, `[{"op":"bogus","path":"/...","value":{}}]`},
		{`{"~":"tilde","a/b":"slash"}`, `[{"op":"replace","path":"/~0","value":1},{"op":"replace","path":"/a~1b","value":2}]`},
		{`{"a":1}`, `[` + strings.Repeat(`{"op":"add","path":"/a","value":1},`, 200) + `{"op":"add","path":"/b","value":2}]`},
	}
	for _, s := range seeds {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, docJSON, opsJSON string) {
		var doc map[string]any
		if err := json.Unmarshal([]byte(docJSON), &doc); err != nil || doc == nil {
			doc = map[string]any{}
		}
		var ops []BodyOp
		if err := json.Unmarshal([]byte(opsJSON), &ops); err != nil {
			ops = []BodyOp{{Op: opsJSON, Path: docJSON}}
		}
		out := ApplyOps(doc, ops)
		if out == nil {
			t.Fatal("ApplyOps must always return a usable object")
		}
		// Result must remain JSON-serializable for the HTTP adapters.
		if _, err := json.Marshal(out); err != nil {
			t.Fatalf("patch result not serializable: %v", err)
		}
	})
}
