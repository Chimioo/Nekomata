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
