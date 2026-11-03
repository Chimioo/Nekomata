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
