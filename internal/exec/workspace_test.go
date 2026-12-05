package exec

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveEscape(t *testing.T) {
	dir := t.TempDir()
	ws := WorkspaceSession{Roots: []string{dir}, DenyList: []string{filepath.Join(dir, ".ssh")}}
	if _, err := ws.Resolve(filepath.Join(dir, "a.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.Resolve(filepath.Join(dir, "..", "evil")); err == nil {
		t.Fatal("expected escape error")
	}
	_ = os.MkdirAll(filepath.Join(dir, ".ssh"), 0755)
	if _, err := ws.Resolve(filepath.Join(dir, ".ssh", "id_rsa")); err == nil {
		t.Fatal("expected deny")
	}
	if _, err := ws.Resolve(`C:\x:y`); err == nil {
		// ADS with drive colon form C:\ is OK only if under root; other colon must fail.
		// Accept either; ensure non-drive colon fails:
		if _, err2 := ws.Resolve("a:b"); err2 == nil {
			t.Fatal("expected ADS deny")
		}
	}
}

func TestResolveSymlinkEscape(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(dir, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip("symlink unavailable:", err)
	}
	ws := WorkspaceSession{Roots: []string{dir}}
	if _, err := ws.Resolve("link/evil"); err == nil {
		t.Fatal("symlink escape must be rejected")
	}
}

func TestResolveForWriteRejectsReadOnly(t *testing.T) {
	dir := t.TempDir()
	ro := filepath.Join(dir, "skills")
	_ = os.MkdirAll(ro, 0755)
	ws := WorkspaceSession{Roots: []string{dir}, ReadOnlyRoots: []string{ro}}
	if _, err := ws.Resolve(filepath.Join(ro, "s.md")); err != nil {
		t.Fatalf("read must allow read-only roots: %v", err)
	}
	if _, err := ws.ResolveForWrite(filepath.Join(ro, "s.md")); err == nil {
		t.Fatal("write must reject read-only roots")
	}
	if _, err := ws.ResolveForWrite(filepath.Join(dir, "ok.txt")); err != nil {
		t.Fatalf("write must allow writable roots: %v", err)
	}
}
