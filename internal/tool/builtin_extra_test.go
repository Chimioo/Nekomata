package tool

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testResolver struct{ root string }

func (r testResolver) Resolve(p string) (string, error) {
	if filepath.IsAbs(p) {
		return p, nil
	}
	return filepath.Join(r.root, p), nil
}

type captureRunner struct {
	lastCwd string
}

func (c *captureRunner) Run(_ context.Context, _ string, cwd string, _ []string, _ time.Duration) (string, string, int, error) {
	c.lastCwd = cwd
	return "ok", "", 0, nil
}

func TestDoReadLineSlicing(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "lines.txt")
	if err := os.WriteFile(p, []byte("L1\nL2\nL3\nL4\nL5"), 0600); err != nil {
		t.Fatal(err)
	}
	reg := NewBuiltin(testResolver{root: dir})

	res, err := reg.Invoke(context.Background(), Call{CallID: "1", Name: "read", ArgsJSON: `{"path":"lines.txt","offset":2,"limit":2}`})
	if err != nil || !res.OK {
		t.Fatalf("read failed: ok=%v err=%v msg=%s", res.OK, err, res.Error)
	}
	if res.Text != "L2\nL3" {
		t.Fatalf("expected L2\\nL3, got %q", res.Text)
	}

	resAll, err := reg.Invoke(context.Background(), Call{CallID: "2", Name: "read", ArgsJSON: `{"path":"lines.txt"}`})
	if err != nil || !resAll.OK {
		t.Fatalf("read all failed: ok=%v err=%v", resAll.OK, err)
	}
	if !strings.Contains(resAll.Text, "L1") || !strings.Contains(resAll.Text, "L5") {
		t.Fatalf("expected full file, got %q", resAll.Text)
	}
}

func TestDoShellDefaultWorkspaceCwd(t *testing.T) {
	dir := t.TempDir()
	runner := &captureRunner{}
	reg := NewBuiltinWithOptions(testResolver{root: dir}, BuiltinOptions{Runner: runner})

	res, err := reg.Invoke(context.Background(), Call{CallID: "1", Name: "shell", ArgsJSON: `{"command":"echo hi"}`})
	if err != nil || !res.OK {
		t.Fatalf("shell failed: ok=%v err=%v msg=%s", res.OK, err, res.Error)
	}
	if runner.lastCwd != dir {
		t.Fatalf("expected default cwd %q, got %q", dir, runner.lastCwd)
	}
}
