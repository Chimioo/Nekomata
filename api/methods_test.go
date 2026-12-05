package api

import "testing"

func TestMethodContractShape(t *testing.T) {
	valid := map[string]bool{
		ScopeNone: true, ScopeObserve: true, ScopeChat: true,
		ScopeAdmin: true, ScopeExecProxy: true,
	}
	seen := map[string]bool{}
	for _, spec := range methodSpecs {
		if spec.Name == "" {
			t.Fatal("method spec with empty name")
		}
		if seen[spec.Name] {
			t.Fatalf("duplicate method spec: %s", spec.Name)
		}
		seen[spec.Name] = true
		if !valid[spec.Scope] {
			t.Fatalf("%s has invalid scope %q", spec.Name, spec.Scope)
		}
	}
	if len(MethodWhitelist) != len(methodSpecs) {
		t.Fatalf("whitelist %d != specs %d", len(MethodWhitelist), len(methodSpecs))
	}
	for i, name := range MethodWhitelist {
		if methodSpecs[i].Name != name {
			t.Fatalf("whitelist[%d]=%s spec=%s (order drift)", i, name, methodSpecs[i].Name)
		}
	}
}

func TestSchemaUsesMethodContract(t *testing.T) {
	schema := Schema()
	methods, ok := schema["methods"].(map[string]any)
	if !ok {
		t.Fatal("schema.methods missing")
	}
	if len(methods) != len(MethodWhitelist) {
		t.Fatalf("schema methods %d != whitelist %d", len(methods), len(MethodWhitelist))
	}
	for _, name := range MethodWhitelist {
		entry, ok := methods[name].(map[string]any)
		if !ok {
			t.Fatalf("schema missing method %s", name)
		}
		if got := entry["scope"]; got != MethodScope(name) {
			t.Fatalf("%s schema scope=%v contract=%s", name, got, MethodScope(name))
		}
		spec, _ := MethodSpecFor(name)
		_, authExempt := entry["auth_exempt"]
		if authExempt != spec.AuthExempt {
			t.Fatalf("%s schema auth_exempt=%v contract=%v", name, authExempt, spec.AuthExempt)
		}
		_, sensitive := entry["sensitive"]
		if sensitive != spec.Sensitive {
			t.Fatalf("%s schema sensitive=%v contract=%v", name, sensitive, spec.Sensitive)
		}
	}
}

func TestUnknownMethodDefaultsToChat(t *testing.T) {
	if MethodScope("no/such-method") != ScopeChat {
		t.Fatal("unknown methods must keep the deny-side chat default")
	}
	if IsAuthExempt("no/such-method") || IsSensitiveMethod("no/such-method") {
		t.Fatal("unknown methods must not gain exemptions")
	}
}
