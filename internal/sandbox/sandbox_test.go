package sandbox

import "testing"

func TestDowngrade(t *testing.T) {
	st, banner := Downgrade("full-access", CapNone)
	if st.Mode != "workspace-write" || banner == "" {
		t.Fatal("expected downgrade + banner")
	}
	st2, _ := Downgrade("workspace-write", CapNone)
	if st2.Mode != "workspace-write" {
		t.Fatal("should stay")
	}
}

func TestEffectivePermDegradesAuto(t *testing.T) {
	if m, _ := EffectivePerm("auto", CapNone); m != "ask" {
		t.Fatalf("auto+none should downgrade to ask, got %s", m)
	}
	if m, _ := EffectivePerm("ask", CapLandlock); m != "ask" {
		t.Fatalf("ask should stay ask, got %s", m)
	}
	st, banner := Downgrade("full-access", CapNone)
	if st.Mode != "workspace-write" || banner == "" {
		t.Fatalf("full-access downgrade: %+v %q", st, banner)
	}
}
