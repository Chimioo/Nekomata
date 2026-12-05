package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestSanitize(t *testing.T) {
	if got := sanitizeName("feature/login"); got != "login" {
		t.Fatalf("got %q", got)
	}
	if got := sanitizeName("  "); got != "" {
		t.Fatalf("empty should stay empty, got %q", got)
	}
	if got := sanitizeName("a/b\\c"); got != "c" {
		t.Fatalf("got %q", got)
	}
}

func TestManagerNonGit(t *testing.T) {
	dir := t.TempDir()
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.List()) != 1 || m.List()[0].ID != "default" {
		t.Fatalf("default missing: %+v", m.List())
	}
	w, err := m.Create("login", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if w.ID != "login" {
		t.Fatalf("id %q", w.ID)
	}
	if _, err := os.Stat(w.Path); err != nil {
		t.Fatalf("worktree dir missing: %v", err)
	}
	if got := m.PathForOrDefault("login"); got != w.Path {
		t.Fatalf("path mismatch")
	}
	// Duplicate name uniquifies.
	w2, err := m.Create("login", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if w2.ID == "login" {
		t.Fatalf("expected uniquified id, got %q", w2.ID)
	}
	// Remove both.
	if err := m.Remove(w2.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(w.ID, false); err != nil {
		t.Fatal(err)
	}
	if len(m.List()) != 1 {
		t.Fatalf("expected only default, got %+v", m.List())
	}
	// Default cannot be removed.
	if err := m.Remove("default", true); err == nil {
		t.Fatalf("expected error removing default")
	}
	// Invalid name.
	if _, err := m.Create("   ", "", ""); err == nil {
		t.Fatalf("expected invalid name error")
	}
}

func TestManagerGitWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init")
	run("config", "user.email", "t@t.t")
	run("config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hi"), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("commit", "-m", "init")
	// Ensure worktrees.json persistence dir exists via manager.
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	w, err := m.Create("feat", "feat-branch", "")
	if err != nil {
		t.Fatal(err)
	}
	if w.Branch != "feat-branch" {
		t.Fatalf("branch %q", w.Branch)
	}
	// Worktree should contain the committed file.
	if _, err := os.Stat(filepath.Join(w.Path, "a.txt")); err != nil {
		t.Fatalf("worktree missing file: %v", err)
	}
	// Branch should exist.
	cmd := exec.Command("git", "branch", "--list", "feat-branch")
	cmd.Dir = dir
	out, _ := cmd.CombinedOutput()
	if len(out) == 0 {
		t.Fatalf("branch not created")
	}
	if err := m.Remove(w.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(w.Path); !os.IsNotExist(err) {
		t.Fatalf("worktree dir still exists")
	}
}

func TestManagerAddExisting(t *testing.T) {
	main := t.TempDir()
	ext := t.TempDir()
	if err := os.WriteFile(filepath.Join(ext, "keep.txt"), []byte("stay"), 0644); err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(main)
	if err != nil {
		t.Fatal(err)
	}
	w, err := m.Add("", ext)
	if err != nil {
		t.Fatal(err)
	}
	if !w.Linked {
		t.Fatalf("linked flag missing")
	}
	if got := m.PathForOrDefault(w.ID); got != w.Path {
		t.Fatalf("path mismatch: %q != %q", got, w.Path)
	}
	// Duplicate paths (including the main root) are rejected.
	if _, err := m.Add("again", ext); err == nil {
		t.Fatalf("expected duplicate path error")
	}
	if _, err := m.Add("root", main); err == nil {
		t.Fatalf("expected duplicate main-root error")
	}
	// Removing a linked workspace only unregisters it.
	if err := m.Remove(w.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(ext, "keep.txt")); err != nil {
		t.Fatalf("linked directory must survive removal: %v", err)
	}
	if len(m.List()) != 1 {
		t.Fatalf("expected only default, got %+v", m.List())
	}
}

func TestManagerAddRelativePath(t *testing.T) {
	main := t.TempDir()
	sub := filepath.Join(main, "sub")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(main)
	if err != nil {
		t.Fatal(err)
	}
	w, err := m.Add("sub", "sub")
	if err != nil {
		t.Fatal(err)
	}
	if w.Path != sub {
		t.Fatalf("relative path should resolve against main root: %q != %q", w.Path, sub)
	}
}

func TestManagerPersistence(t *testing.T) {
	dir := t.TempDir()
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create("one", "", ""); err != nil {
		t.Fatal(err)
	}
	m2, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m2.Get("one"); err != nil {
		t.Fatalf("persistence lost: %v", err)
	}
}

func TestContext(t *testing.T) {
	bg := WorkspaceIDFrom(nil)
	if bg != "default" {
		t.Fatalf("got %q", bg)
	}
}
