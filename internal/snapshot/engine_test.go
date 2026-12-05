package snapshot

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComputeFileDiff_BasicAndHunks(t *testing.T) {
	oldSrc := "line1\nline2\nline3\nline4\nline5\nline6\nline7\nline8\nline9\nline10\n"
	newSrc := "line1\nline2_mod\nline3\nline4\nline5\nline6\nline7\nline8\nline9\nline10\nline11\n"

	fd := ComputeFileDiff("a.txt", "a.txt", StatusModified, []byte(oldSrc), []byte(newSrc), 2)
	if fd.IsBinary {
		t.Fatal("expected text diff")
	}
	if fd.Additions != 2 || fd.Deletions != 1 {
		t.Fatalf("unexpected stats: +%d -%d", fd.Additions, fd.Deletions)
	}
	if len(fd.Hunks) != 2 {
		t.Fatalf("expected 2 separate hunks with context=2, got %d", len(fd.Hunks))
	}
	if !strings.Contains(fd.Diff, "@@ -1,4 +1,4 @@") {
		t.Fatalf("unexpected first hunk header in:\n%s", fd.Diff)
	}
	if !strings.Contains(fd.Diff, "+line2_mod") || !strings.Contains(fd.Diff, "-line2") || !strings.Contains(fd.Diff, "+line11") {
		t.Fatalf("missing expected diff lines:\n%s", fd.Diff)
	}
}

func TestComputeFileDiff_BinaryAndCRLF(t *testing.T) {
	bin := ComputeFileDiff("", "img.png", StatusAdded, nil, []byte{0x89, 0x50, 0x4e, 0x47, 0x00, 0x01}, 3)
	if !bin.IsBinary || !strings.Contains(bin.Diff, "Binary files") {
		t.Fatalf("expected binary diff, got %+v", bin)
	}

	// CRLF vs LF should normalize cleanly without bogus whole-file diff.
	crlf := ComputeFileDiff("f.txt", "f.txt", StatusModified, []byte("a\r\nb\r\n"), []byte("a\nb\nc\n"), 3)
	if crlf.Additions != 1 || crlf.Deletions != 0 {
		t.Fatalf("expected +1 -0 for CRLF->LF with 1 added line, got +%d -%d\n%s", crlf.Additions, crlf.Deletions, crlf.Diff)
	}
}

func TestEngine_SnapshotDiffAndRollback(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(rel string) (string, bool) {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return "", false
		}
		return string(b), true
	}

	write("main.go", "package main\nfunc main() {}\n")
	write("keep.txt", "unchanged\n")
	write("remove_me.txt", "bye\n")
	write(".gitignore", "*.log\nignored_dir/\n")
	write("debug.log", "ignored\n")
	write("ignored_dir/x.txt", "ignored\n")

	eng, err := NewEngine(root, "")
	if err != nil {
		t.Fatal(err)
	}
	base, err := eng.EnsureBaseline(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if base.FileCount != 4 { // main.go, keep.txt, remove_me.txt, .gitignore
		t.Fatalf("expected 4 tracked files, got %d", base.FileCount)
	}

	// Modify, add, delete, and rename.
	write("main.go", "package main\nfunc main() { println(1) }\n")
	write("sub/added.txt", "new file\nline2\n")
	if err := os.Remove(filepath.Join(root, "remove_me.txt")); err != nil {
		t.Fatal(err)
	}

	// Diff baseline -> working.
	diff1, err := eng.Diff(ctx, RefBaseline, RefWorking, DiffOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if diff1.Engine != "nekomata" {
		t.Fatalf("expected engine=nekomata, got %q", diff1.Engine)
	}
	byPath := map[string]FileDiff{}
	for _, f := range diff1.Files {
		byPath[f.Path] = f
	}
	if byPath["main.go"].Status != StatusModified {
		t.Fatalf("expected main.go modified, got %+v", byPath["main.go"])
	}
	if byPath["sub/added.txt"].Status != StatusAdded || byPath["sub/added.txt"].Additions != 2 {
		t.Fatalf("expected sub/added.txt added (+2), got %+v", byPath["sub/added.txt"])
	}
	if byPath["remove_me.txt"].Status != StatusDeleted || byPath["remove_me.txt"].Deletions != 1 {
		t.Fatalf("expected remove_me.txt deleted (-1), got %+v", byPath["remove_me.txt"])
	}
	if _, ok := byPath["debug.log"]; ok {
		t.Fatal("debug.log should be ignored")
	}

	// Capture checkpoint 1.
	cp1, err := eng.Capture(ctx, CaptureOpts{Label: "after edit", ThreadID: "t1", TurnID: "turn1"})
	if err != nil {
		t.Fatal(err)
	}

	// Further edit: rename keep.txt -> kept.txt.
	if err := os.Rename(filepath.Join(root, "keep.txt"), filepath.Join(root, "kept.txt")); err != nil {
		t.Fatal(err)
	}
	diffRename, err := eng.Diff(ctx, cp1.ID, RefWorking, DiffOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(diffRename.Files) != 1 || diffRename.Files[0].Status != StatusRenamed || diffRename.Files[0].OldPath != "keep.txt" || diffRename.Files[0].Path != "kept.txt" {
		t.Fatalf("expected rename keep.txt -> kept.txt, got %+v", diffRename.Files)
	}

	// Selective rollback of main.go only to baseline.
	rbSel, err := eng.Rollback(ctx, RefBaseline, []string{"main.go"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rbSel.Restored) != 1 || rbSel.Restored[0] != "main.go" {
		t.Fatalf("expected main.go restored, got %+v", rbSel)
	}
	if got, _ := read("main.go"); got != "package main\nfunc main() {}\n" {
		t.Fatalf("main.go not rolled back: %q", got)
	}
	if _, ok := read("sub/added.txt"); !ok {
		t.Fatal("selective rollback should not delete sub/added.txt")
	}

	// Full rollback to baseline.
	rbFull, err := eng.Rollback(ctx, RefBaseline, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rbFull.SafetySnapshotID == "" {
		t.Fatal("expected safety snapshot ID")
	}
	if _, ok := read("sub/added.txt"); ok {
		t.Fatal("sub/added.txt should be deleted on full rollback")
	}
	if got, ok := read("remove_me.txt"); !ok || got != "bye\n" {
		t.Fatalf("remove_me.txt should be restored, got ok=%v %q", ok, got)
	}
	if got, ok := read("keep.txt"); !ok || got != "unchanged\n" {
		t.Fatalf("keep.txt should be restored, got ok=%v %q", ok, got)
	}
	if _, ok := read("kept.txt"); ok {
		t.Fatal("kept.txt should be deleted on full rollback")
	}

	// Undo the rollback using SafetySnapshotID!
	if _, err := eng.Rollback(ctx, rbFull.SafetySnapshotID, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := read("sub/added.txt"); !ok {
		t.Fatal("undoing rollback should restore sub/added.txt")
	}

	// Prune keeps baseline + last 1 snapshot.
	removed, err := eng.Prune(1)
	if err != nil {
		t.Fatal(err)
	}
	if removed == 0 {
		t.Fatal("expected Prune to remove older snapshots")
	}
	list, err := eng.List("", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) < 1 || len(list) > 2 {
		t.Fatalf("unexpected remaining snapshot count after Prune(1): %d", len(list))
	}
}

func TestComputeFileDiff_TrimmingAndZeroContext(t *testing.T) {
	var oldB, newB strings.Builder
	for i := 1; i <= 500; i++ {
		fmt.Fprintf(&oldB, "line_%d\n", i)
		if i == 250 {
			fmt.Fprintf(&newB, "line_%d_edited\n", i)
		} else {
			fmt.Fprintf(&newB, "line_%d\n", i)
		}
	}
	fd0 := ComputeFileDiff("big.txt", "big.txt", StatusModified, []byte(oldB.String()), []byte(newB.String()), 0)
	if fd0.Additions != 1 || fd0.Deletions != 1 || len(fd0.Hunks) != 1 {
		t.Fatalf("unexpected zero-context diff: %+v", fd0)
	}
	if fd0.Hunks[0].OldStart != 250 || fd0.Hunks[0].NewStart != 250 {
		t.Fatalf("unexpected hunk start for context=0: %+v", fd0.Hunks[0])
	}
}

func TestEngine_DiffSkipContentAndPaths(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.txt", "one\n")
	write("b.txt", "two\n")

	eng, err := NewEngine(root, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.EnsureBaseline(ctx); err != nil {
		t.Fatal(err)
	}

	write("a.txt", "one_mod\n")
	write("b.txt", "two_mod\n")
	write("c.txt", "three\n")

	skipRes, err := eng.Diff(ctx, RefBaseline, RefWorking, DiffOpts{SkipContent: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(skipRes.Files) != 3 {
		t.Fatalf("expected 3 changed files with SkipContent, got %d", len(skipRes.Files))
	}
	for _, f := range skipRes.Files {
		if f.Diff != "" || len(f.Hunks) != 0 {
			t.Fatalf("expected empty diff/hunks with SkipContent, got %+v", f)
		}
	}

	pathRes, err := eng.Diff(ctx, RefBaseline, RefWorking, DiffOpts{Paths: []string{"b.txt", "c.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(pathRes.Files) != 2 || pathRes.Files[0].Path != "b.txt" || pathRes.Files[1].Path != "c.txt" {
		t.Fatalf("unexpected Paths-filtered diff: %+v", pathRes.Files)
	}
}

func BenchmarkComputeFileDiff(b *testing.B) {
	var oldB, newB strings.Builder
	for i := 0; i < 1000; i++ {
		fmt.Fprintf(&oldB, "func item_%d() { return %d }\n", i, i)
		if i == 250 || i == 750 {
			fmt.Fprintf(&newB, "func item_%d() { return %d + 1 }\n", i, i)
		} else {
			fmt.Fprintf(&newB, "func item_%d() { return %d }\n", i, i)
		}
	}
	oldBytes := []byte(oldB.String())
	newBytes := []byte(newB.String())
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		fd := ComputeFileDiff("bench.go", "bench.go", StatusModified, oldBytes, newBytes, 3)
		if fd.Additions != 2 || fd.Deletions != 2 {
			b.Fatalf("unexpected diff: +%d -%d", fd.Additions, fd.Deletions)
		}
	}
}
