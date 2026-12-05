package gateway

import (
	"testing"
	"time"
)

func TestApprovalFirstWins(t *testing.T) {
	a := NewApprovals()
	id := a.Request("th", "shell", "tool", map[string]any{"cmd": "rm"})
	won, st := a.Respond(id, true, "dev1", nil)
	if !won || st != "approved" {
		t.Fatalf("first should win: %v %s", won, st)
	}
	won2, st2 := a.Respond(id, false, "dev2", nil)
	if won2 {
		t.Fatal("second must lose")
	}
	if st2 != "approved" {
		t.Fatalf("loser sees winner status, got %s", st2)
	}
}

func TestApprovalExpiry(t *testing.T) {
	a := NewApprovals()
	a.ApprovalTimeout = time.Millisecond
	id := a.Request("th", "shell", "tool", nil)
	time.Sleep(5 * time.Millisecond)
	exp := a.SweepExpires()
	if len(exp) != 1 || exp[0] != id {
		t.Fatalf("expected expiry, got %v", exp)
	}
	ap, _ := a.Get(id)
	if ap.Status != "expired" {
		t.Fatal("should be expired")
	}
}

func TestElicitNoExpiry(t *testing.T) {
	a := NewApprovals()
	a.ApprovalTimeout = time.Millisecond
	id := a.ElicitRequest("th", nil, "pick one")
	time.Sleep(5 * time.Millisecond)
	if n := len(a.SweepExpires()); n != 0 {
		t.Fatal("elicit must never auto-expire")
	}
	if !a.ElicitRespond(id, map[string]any{"v": 1}) {
		t.Fatal("respond should win")
	}
	if a.ElicitRespond(id, nil) {
		t.Fatal("double respond must lose")
	}
	if n := a.ElicitCancel("th"); n != 0 {
		t.Fatal("answered elicit not cancellable")
	}
}

func TestApprovalEvictionBounded(t *testing.T) {
	a := NewApprovals()
	for i := 0; i < 2100; i++ {
		id := a.Request("th", "shell", "tool", nil)
		a.Respond(id, true, "d", nil)
	}
	if len(a.items) > maxApprovals {
		t.Fatalf("approvals must evict, got %d", len(a.items))
	}
	pend := a.Request("th", "shell", "tool", nil)
	if _, ok := a.Get(pend); !ok {
		t.Fatal("pending must survive eviction")
	}
}
