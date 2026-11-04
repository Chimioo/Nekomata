package obs

import (
	"strings"
	"testing"
	"time"
)

func TestRedactSecrets(t *testing.T) {
	in := "Authorization: Bearer abcdefghijklmnop\napi_key=sk-1234567890\n-----BEGIN RSA PRIVATE KEY-----\nMIIE\n-----END RSA PRIVATE KEY-----"
	out := Redact(in)
	for _, bad := range []string{"abcdefghijklmnop", "sk-1234567890", "MIIE"} {
		if strings.Contains(out, bad) {
			t.Fatalf("secret leaked: %q -> %q", bad, out)
		}
	}
}

func TestInspectorRingAndIsolation(t *testing.T) {
	insp := NewInspector(2, time.Minute)
	insp.Add(RequestSnapshot{ThreadID: "a", RedactedReq: "api_key=x", RespHead: "ok"})
	insp.Add(RequestSnapshot{ThreadID: "b", RedactedReq: "req2"})
	insp.Add(RequestSnapshot{ThreadID: "a", RedactedReq: "req3"})
	all := insp.List("")
	if len(all) != 2 {
		t.Fatalf("ring size: %d", len(all))
	}
	if len(insp.List("b")) != 1 {
		t.Fatal("thread filter lost b")
	}
	for _, s := range all {
		if strings.Contains(s.RedactedReq, "api_key=") {
			t.Fatal("inspector must redact")
		}
	}
}
