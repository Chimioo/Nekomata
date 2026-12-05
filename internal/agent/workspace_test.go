package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"nekomata/internal/ctxeng"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
	"nekomata/internal/workspace"
)

func testWorkspaceService(t *testing.T, mainRoot string) *Service {
	t.Helper()
	st, _ := store.OpenMemory()
	eng := ctxeng.New(st)
	hub := provider.NewHub()
	hub.Add("fake", &provider.FakeProvider{Text: "hi"}, []string{"fake-1"})
	rt := New(st, eng, hub, tool.NewDynamic())
	rt.WorkspaceRoot = mainRoot
	mgr, err := workspace.NewManager(mainRoot)
	if err != nil {
		t.Fatal(err)
	}
	rt.WorkspaceLookup = mgr.PathForOrDefault
	svc := NewService(rt)
	svc.WsManager = mgr
	rt.TrustedLookup = svc.IsTrusted
	return svc
}

func TestWorkspaceCreateMoveFS(t *testing.T) {
	main := t.TempDir()
	svc := testWorkspaceService(t, main)

	// Default workspace present and trusted? New empty dir has empty fingerprint.
	list, err := svc.WorkspaceList()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0]["id"] != "default" {
		t.Fatalf("default missing: %+v", list)
	}

	w, err := svc.WorkspaceCreate("login", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if w["id"] != "login" {
		t.Fatalf("id %v", w["id"])
	}

	// FS isolation: write same relative path in two workspaces.
	if _, err := svc.FSWrite("default", "hello.txt", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.FSWrite("login", "hello.txt", "work"); err != nil {
		t.Fatal(err)
	}
	gotMain, err := svc.FSRead("default", "hello.txt", 0, 0)
	if err != nil || gotMain != "main" {
		t.Fatalf("main read %q %v", gotMain, err)
	}
	gotWork, err := svc.FSRead("login", "hello.txt", 0, 0)
	if err != nil || gotWork != "work" {
		t.Fatalf("work read %q %v", gotWork, err)
	}
	// Absolute escape blocked (outside workspace).
	if _, err := svc.FSRead("login", filepath.Join(main, "hello.txt"), 0, 0); err == nil {
		// main/hello.txt is outside login worktree (sibling), must be rejected.
		t.Fatalf("expected scope error for cross-workspace absolute path")
	}

	// Thread create + move.
	th, err := svc.CreateThread("default", "t")
	if err != nil {
		t.Fatal(err)
	}
	moved, err := svc.ThreadMove(th.ID, "login")
	if err != nil {
		t.Fatal(err)
	}
	if moved.ProjectID != "login" {
		t.Fatalf("moved project %q", moved.ProjectID)
	}

	// Remove blocked while threads remain.
	if err := svc.WorkspaceRemove("login", false); err == nil {
		t.Fatalf("expected conflict removing workspace with threads")
	}
	// Force removes.
	if err := svc.WorkspaceRemove("login", true); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceAddExistingDirectory(t *testing.T) {
	main := t.TempDir()
	svc := testWorkspaceService(t, main)
	ext := t.TempDir()
	if err := os.WriteFile(filepath.Join(ext, "readme.txt"), []byte("linked"), 0644); err != nil {
		t.Fatal(err)
	}
	w, err := svc.WorkspaceAdd("shared", ext)
	if err != nil {
		t.Fatal(err)
	}
	if w["linked"] != true {
		t.Fatalf("linked flag missing: %+v", w)
	}
	got, err := svc.FSRead("shared", "readme.txt", 0, 0)
	if err != nil || got != "linked" {
		t.Fatalf("read from linked workspace = %q, %v", got, err)
	}
	// Removal unregisters without touching the directory.
	if err := svc.WorkspaceRemove("shared", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(ext, "readme.txt")); err != nil {
		t.Fatalf("linked file removed: %v", err)
	}
}

func TestWorkspaceTrustPerWorkspace(t *testing.T) {
	main := t.TempDir()
	svc := testWorkspaceService(t, main)
	// Seed a project file so fingerprints are non-empty and differ per workspace.
	if err := os.WriteFile(filepath.Join(main, "AGENTS.md"), []byte("main"), 0644); err != nil {
		t.Fatal(err)
	}
	w, err := svc.WorkspaceCreate("iso", "", "")
	if err != nil {
		t.Fatal(err)
	}
	// Both start untrusted.
	if svc.IsTrusted("default") {
		t.Fatalf("default should start untrusted")
	}
	if svc.IsTrusted("iso") {
		t.Fatalf("iso should start untrusted")
	}
	// Approve default only.
	if err := svc.ApproveTrust("default", "dev"); err != nil {
		t.Fatal(err)
	}
	if !svc.IsTrusted("default") {
		t.Fatalf("default should be trusted after approve")
	}
	if svc.IsTrusted("iso") {
		t.Fatalf("iso must stay untrusted")
	}
	// Approve iso.
	if err := svc.ApproveTrust(w["id"].(string), "dev"); err != nil {
		t.Fatal(err)
	}
	if !svc.IsTrusted("iso") {
		t.Fatalf("iso should be trusted now")
	}
	_ = context.Background()
}

func TestWorkspaceDiff(t *testing.T) {
	main := t.TempDir()
	if err := os.WriteFile(filepath.Join(main, "main.go"), []byte("package main\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	svc := testWorkspaceService(t, main)

	// Initialize baseline on a non-git directory (works without git!).
	initial, err := svc.WorkspaceDiff("default")
	if err != nil {
		t.Fatal(err)
	}
	if initial["engine"] != "nekomata" || initial["is_git"] != false {
		t.Fatalf("expected engine=nekomata, is_git=false, got %+v", initial)
	}
	if len(initial["files"].([]map[string]any)) != 0 {
		t.Fatalf("expected clean initial baseline, got %+v", initial)
	}

	// Modify existing file + add new file.
	if err := os.WriteFile(filepath.Join(main, "main.go"), []byte("package main\nfunc main() { println(1) }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(main, "notes.txt"), []byte("hello\nworld\n"), 0644); err != nil {
		t.Fatal(err)
	}

	res, err := svc.WorkspaceDiff("default")
	if err != nil {
		t.Fatal(err)
	}
	files := res["files"].([]map[string]any)
	byPath := map[string]map[string]any{}
	for _, f := range files {
		byPath[f["path"].(string)] = f
	}
	if byPath["main.go"] == nil || byPath["notes.txt"] == nil {
		t.Fatalf("expected main.go and notes.txt in diff, got %+v", files)
	}
	if byPath["main.go"]["status"] != "modified" || byPath["notes.txt"]["status"] != "added" {
		t.Fatalf("unexpected statuses: main.go=%v notes.txt=%v", byPath["main.go"]["status"], byPath["notes.txt"]["status"])
	}
	if res["additions"].(int) < 3 || res["deletions"].(int) < 1 {
		t.Fatalf("unexpected diff stats: %+v", res)
	}

	// Capture manual checkpoint, edit again, compare snapshots, and rollback.
	cp, err := svc.WorkspaceSnapshotCreate("default", "v1", "th_1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(main, "main.go"), []byte("package main\nfunc main() { println(2) }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cmp, err := svc.WorkspaceCompare("default", cp["id"].(string), "working", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(cmp["files"].([]map[string]any)) != 1 {
		t.Fatalf("expected 1 changed file since checkpoint, got %+v", cmp)
	}

	rb, err := svc.WorkspaceRollback("default", "baseline", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rb["safety_snapshot_id"] == "" {
		t.Fatalf("expected safety_snapshot_id in rollback result: %+v", rb)
	}
	afterRB, err := svc.WorkspaceDiff("default")
	if err != nil {
		t.Fatal(err)
	}
	if len(afterRB["files"].([]map[string]any)) != 0 {
		t.Fatalf("expected clean workspace after rollback to baseline, got %+v", afterRB)
	}

	snaps, err := svc.WorkspaceSnapshots("default", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) < 3 {
		t.Fatalf("expected >=3 snapshots (baseline, v1, pre_rollback), got %d", len(snaps))
	}
}

func TestWorkspaceThreadDiff(t *testing.T) {
	main := t.TempDir()
	if err := os.WriteFile(filepath.Join(main, "a.txt"), []byte("v1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(main, "b.txt"), []byte("v1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	svc := testWorkspaceService(t, main)

	// Session 1 starts and modifies a.txt.
	th1, err := svc.CreateThread("default", "session 1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(main, "a.txt"), []byte("v2_s1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	d1, err := svc.WorkspaceThreadDiff("default", th1.ID)
	if err != nil {
		t.Fatal(err)
	}
	files1 := d1["files"].([]map[string]any)
	if len(files1) != 1 || files1[0]["path"] != "a.txt" {
		t.Fatalf("expected only a.txt in session 1 diff, got %+v", files1)
	}

	// Session 2 starts after a.txt was already modified; its diff starts clean.
	th2, err := svc.CreateThread("default", "session 2")
	if err != nil {
		t.Fatal(err)
	}
	d2Init, err := svc.WorkspaceThreadDiff("default", th2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(d2Init["files"].([]map[string]any)) != 0 {
		t.Fatalf("expected clean initial diff for session 2, got %+v", d2Init["files"])
	}

	// Session 2 modifies b.txt; its diff should show only b.txt, not a.txt.
	if err := os.WriteFile(filepath.Join(main, "b.txt"), []byte("v2_s2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	d2, err := svc.WorkspaceThreadDiff("default", th2.ID)
	if err != nil {
		t.Fatal(err)
	}
	files2 := d2["files"].([]map[string]any)
	if len(files2) != 1 || files2[0]["path"] != "b.txt" {
		t.Fatalf("expected only b.txt in session 2 diff, got %+v", files2)
	}

	// Unknown thread with no snapshots returns empty diff.
	dMissing, err := svc.WorkspaceThreadDiff("default", "th_missing")
	if err != nil {
		t.Fatal(err)
	}
	if len(dMissing["files"].([]map[string]any)) != 0 {
		t.Fatalf("expected empty diff for thread without snapshots, got %+v", dMissing)
	}

	// Empty threadID falls back to workspace baseline diff (both a.txt and b.txt).
	dAll, err := svc.WorkspaceThreadDiff("default", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(dAll["files"].([]map[string]any)) != 2 {
		t.Fatalf("expected 2 files in workspace baseline diff, got %+v", dAll["files"])
	}
}
