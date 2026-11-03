package perm

import "testing"

func TestDenyBeatsAllow(t *testing.T) {
	rules := []Rule{{Allow: []string{"read"}, Deny: []string{"read"}}}
	d := Decide("read", "x", rules, "ask")
	if d.Verdict != "deny" {
		t.Fatal("deny should win")
	}
}

func TestAskPattern(t *testing.T) {
	rules := []Rule{{Ask: []string{"shell(git push*)"}}}
	d := Decide("shell", "git push origin", rules, "auto-edit")
	if d.Verdict != "ask" {
		t.Fatalf("expected ask, got %s", d.Verdict)
	}
}

func TestReadonlyMode(t *testing.T) {
	d := Decide("shell", "ls", nil, "readonly")
	if d.Verdict != "deny" {
		t.Fatal("readonly should deny shell")
	}
	d2 := Decide("read", "f", nil, "readonly")
	if d2.Verdict != "allow" {
		t.Fatal("readonly should allow read")
	}
}

func TestCapHook(t *testing.T) {
	h := Decision{"allow", "h", "low"}
	p := Decision{"ask", "p", "med"}
	c := CapHook(h, p)
	if c.Verdict != "ask" {
		t.Fatal("hook allow must cap to ask")
	}
}
