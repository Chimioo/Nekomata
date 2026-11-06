package obs

import (
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	in := `api_key=sk-abcDEF1234567890XYZ extra -----BEGIN PRIVATE KEY----- secret -----END PRIVATE KEY----- Bearer abcdefgh1234 url secret://mytoken`
	out := Redact(in)
	if strings.Contains(out, "sk-abcDEF1234567890XYZ") {
		t.Fatal("key not redacted")
	}
	if strings.Contains(out, "PRIVATE KEY----- secret") {
		t.Fatal("pem not redacted")
	}
	if strings.Contains(out, "secret://mytoken") {
		t.Fatal("secret ref not redacted")
	}
}

func TestRedactBootstrapToken(t *testing.T) {
	const tok = "550e8400-e29b-41d4-a716-446655440000"
	in := `{"jsonrpc":"2.0","id":"1","method":"initialize","params":{"protocol":"nmp/1.0","bootstrap_token":"` + tok + `"}}`
	out := Redact(in)
	if strings.Contains(out, tok) {
		t.Fatalf("bootstrap token not redacted: %s", out)
	}
	if !strings.Contains(out, `"bootstrap_token":"[REDACTED]"`) {
		t.Fatalf("bootstrap token must mask in place: %s", out)
	}
	// Case-insensitive key spelling is masked too.
	out = Redact(`{"BOOTSTRAP_TOKEN" : "abc123"}}`)
	if strings.Contains(out, "abc123") {
		t.Fatalf("case variant not redacted: %s", out)
	}
}
