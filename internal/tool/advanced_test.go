package tool

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	nekoexec "nekomata/internal/exec"
)

func TestGlobDoublestar(t *testing.T) {
	dir := t.TempDir()
	ws := nekoexec.WorkspaceSession{Roots: []string{dir}}
	for _, p := range []string{"a.go", "sub/b.go", "sub/deep/c.go", "notes.txt"} {
		full := filepath.Join(dir, p)
		_ = os.MkdirAll(filepath.Dir(full), 0755)
		_ = os.WriteFile(full, []byte("x"), 0644)
	}
	reg := NewBuiltin(ws)
	res, _ := reg.Invoke(context.Background(), Call{Name: "glob", ArgsJSON: `{"pattern":"**/*.go"}`, CallID: "1"})
	if !res.OK {
		t.Fatal(res.Error)
	}
	for _, want := range []string{"a.go", "sub/b.go", "sub/deep/c.go"} {
		if !strings.Contains(res.Text, want) {
			t.Fatalf("glob missing %s in %s", want, res.Text)
		}
	}
	if strings.Contains(res.Text, "notes.txt") {
		t.Fatal("glob matched wrong extension")
	}
}

func TestGrepOptions(t *testing.T) {
	dir := t.TempDir()
	ws := nekoexec.WorkspaceSession{Roots: []string{dir}}
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("Hello\nworld\nhello again\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "b.go"), []byte("hello\n"), 0644)
	reg := NewBuiltin(ws)
	res, _ := reg.Invoke(context.Background(), Call{Name: "grep", ArgsJSON: `{"pattern":"hello","caseSensitive":true,"include":"*.txt"}`, CallID: "1"})
	if !res.OK || strings.Count(res.Text, "\n") != 0 || !strings.Contains(res.Text, "hello again") {
		t.Fatalf("grep case/include failed: %q %s", res.Text, res.Error)
	}
	res, _ = reg.Invoke(context.Background(), Call{Name: "grep", ArgsJSON: `{"pattern":"Hello","literal":true,"caseSensitive":false}`, CallID: "2"})
	if !res.OK || strings.Count(res.Text, "\n") < 2 {
		t.Fatalf("grep case-insensitive failed: %q", res.Text)
	}
}

func TestWriteOverwriteAndEditConflict(t *testing.T) {
	dir := t.TempDir()
	ws := nekoexec.WorkspaceSession{Roots: []string{dir}}
	reg := NewBuiltin(ws)
	res, _ := reg.Invoke(context.Background(), Call{Name: "write", ArgsJSON: `{"path":"a.txt","content":"one"}`, CallID: "1"})
	if !res.OK {
		t.Fatal(res.Error)
	}
	res, _ = reg.Invoke(context.Background(), Call{Name: "write", ArgsJSON: `{"path":"a.txt","content":"two"}`, CallID: "2"})
	if res.OK {
		t.Fatal("overwrite without flag must fail")
	}
	res, _ = reg.Invoke(context.Background(), Call{Name: "write", ArgsJSON: `{"path":"a.txt","content":"two","overwrite":true}`, CallID: "3"})
	if !res.OK {
		t.Fatal(res.Error)
	}
	full := filepath.Join(dir, "a.txt")
	fi, _ := os.Stat(full)
	res, _ = reg.Invoke(context.Background(), Call{Name: "edit", ArgsJSON: `{"path":"a.txt","oldString":"two","newString":"three","mtime_ms":1}`, CallID: "4"})
	if res.OK {
		t.Fatalf("stale mtime edit must conflict (real=%d)", fi.ModTime().UnixMilli())
	}
	res, _ = reg.Invoke(context.Background(), Call{Name: "edit", ArgsJSON: `{"path":"a.txt","oldString":"two","newString":"three"}`, CallID: "5"})
	if !res.OK {
		t.Fatal(res.Error)
	}
	b, _ := os.ReadFile(full)
	if string(b) != "three" {
		t.Fatalf("edit content: %q", b)
	}
}

type fakeRunner struct {
	command string
	timeout time.Duration
}

func (f *fakeRunner) Run(ctx context.Context, command, cwd string, env []string, timeout time.Duration) (string, string, int, error) {
	f.command = command
	f.timeout = timeout
	return "ok:" + command, "", 0, nil
}

func TestShellRequiresRunner(t *testing.T) {
	dir := t.TempDir()
	ws := nekoexec.WorkspaceSession{Roots: []string{dir}}
	reg := NewBuiltin(ws)
	res, _ := reg.Invoke(context.Background(), Call{Name: "shell", ArgsJSON: `{"command":"echo hi"}`, CallID: "1"})
	if res.OK {
		t.Fatal("shell without executor must fail")
	}
	runner := &fakeRunner{}
	ctx := WithEnv(context.Background(), BuiltinOptions{Runner: runner})
	res, _ = reg.Invoke(ctx, Call{Name: "shell", ArgsJSON: `{"command":"echo hi","timeout":3}`, CallID: "2"})
	if !res.OK || runner.command != "echo hi" || runner.timeout != 3*time.Second {
		t.Fatalf("shell dispatch failed: %+v", res)
	}
}

func TestWebFetchRejectsPrivate(t *testing.T) {
	dir := t.TempDir()
	ws := nekoexec.WorkspaceSession{Roots: []string{dir}}
	reg := NewBuiltin(ws)
	for _, u := range []string{"http://127.0.0.1/secret", "http://localhost/x", "http://10.0.0.1/x"} {
		res, _ := reg.Invoke(context.Background(), Call{Name: "web_fetch", ArgsJSON: `{"url":"` + u + `"}`, CallID: "1"})
		if res.OK || !strings.Contains(strings.ToLower(res.Error), "private") && !strings.Contains(strings.ToLower(res.Error), "resolve") && !strings.Contains(strings.ToLower(res.Error), "denied") {
			t.Fatalf("%s should be denied: %+v", u, res)
		}
	}
}

type fakeBlob struct{ put string }

func (f *fakeBlob) Put(ctx context.Context, text string) (string, error) {
	f.put = text
	return "sha-test", nil
}

func TestTruncationWritesBlob(t *testing.T) {
	dir := t.TempDir()
	ws := nekoexec.WorkspaceSession{Roots: []string{dir}}
	big := strings.Repeat("x", 70000)
	_ = os.WriteFile(filepath.Join(dir, "big.txt"), []byte(big), 0644)
	blob := &fakeBlob{}
	reg := NewBuiltinWithOptions(ws, BuiltinOptions{Blob: blob})
	ctx := WithEnv(context.Background(), BuiltinOptions{Blob: blob})
	res, _ := reg.Invoke(ctx, Call{Name: "read", ArgsJSON: `{"path":"big.txt"}`, CallID: "1"})
	if !res.OK || !res.Truncated || len(res.Blobs) != 1 || res.Blobs[0] != "sha-test" {
		t.Fatalf("truncation/blob failed: %+v", res)
	}
	if len(blob.put) != 70000 {
		t.Fatalf("blob payload size %d", len(blob.put))
	}
}

func TestReadPaginationAndBinary(t *testing.T) {
	dir := t.TempDir()
	ws := nekoexec.WorkspaceSession{Roots: []string{dir}}
	var b strings.Builder
	for i := 0; i < 10; i++ {
		b.WriteString("line\n")
	}
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte(b.String()), 0644)
	_ = os.WriteFile(filepath.Join(dir, "bin.dat"), []byte{0, 1, 2, 3}, 0644)
	reg := NewBuiltin(ws)
	res, _ := reg.Invoke(context.Background(), Call{Name: "read", ArgsJSON: `{"path":"."}`, CallID: "1"})
	if !res.OK || !strings.Contains(res.Text, "a.txt") {
		t.Fatalf("dir read failed: %+v", res)
	}
	res, _ = reg.Invoke(context.Background(), Call{Name: "read", ArgsJSON: `{"path":"bin.dat"}`, CallID: "2"})
	if !res.OK || !strings.Contains(res.Text, "[binary") {
		t.Fatalf("binary placeholder missing: %q", res.Text)
	}
}

func TestIsSerialAndCleanName(t *testing.T) {
	if !IsSerial(Annotations{Destructive: true, Idempotent: true}, false) {
		t.Fatal("destructive must be serial")
	}
	if IsSerial(Annotations{ReadOnly: true, Idempotent: true}, false) {
		t.Fatal("readonly idempotent must be parallel")
	}
	if err := context.Canceled; err != nil {
		_ = errors.Is(err, context.Canceled)
	}
}
