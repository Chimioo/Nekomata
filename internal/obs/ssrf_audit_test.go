package obs

import (
	"context"
	"os"
	"testing"
)

func TestCheckOutboundHost(t *testing.T) {
	ctx := context.Background()
	if err := CheckOutboundHost(ctx, "169.254.169.254", true); err == nil {
		t.Fatal("metadata IP must be denied even with loopback allowed")
	}
	if err := CheckOutboundHost(ctx, "127.0.0.1", false); err == nil {
		t.Fatal("loopback must be denied in strict mode")
	}
	if err := CheckOutboundHost(ctx, "127.0.0.1", true); err != nil {
		t.Fatalf("loopback must pass when allowed: %v", err)
	}
	if err := CheckOutboundHost(ctx, "10.1.2.3", true); err == nil {
		t.Fatal("LAN must be denied even with loopback allowed")
	}
}

func TestAuditRotation(t *testing.T) {
	dir := t.TempDir()
	p := dir + "/audit.jsonl"
	a := NewAudit(p)
	a.MaxBytes = 64
	for i := 0; i < 20; i++ {
		a.Append(map[string]any{"i": i, "pad": "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"})
	}
	b, err := os.ReadFile(p + ".1")
	if err != nil || len(b) == 0 {
		t.Fatalf("rotation file missing: %v len=%d", err, len(b))
	}
}
