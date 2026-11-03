package tool

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	nekoexec "nekomata/internal/exec"
)

func testWS(t *testing.T) nekoexec.WorkspaceSession {
	dir := t.TempDir()
	return nekoexec.WorkspaceSession{Roots: []string{dir}, DenyList: []string{filepath.Join(dir, ".ssh")}}
}

func TestCleanName(t *testing.T) {
	if CleanName("MCP__Server__Get Foo!") != "mcp__server__get_foo_" {
		t.Fatalf("got %s", CleanName("MCP__Server__Get Foo!"))
	}
	long := ""
	for i := 0; i < 100; i++ {
		long += "a"
	}
	if len(CleanName(long)) != 64 {
		t.Fatal("truncate length wrong")
	}
}

func TestSerialPredicate(t *testing.T) {
	if !IsSerial(Annotations{ReadOnly: true, Idempotent: true}, true) {
		t.Fatal("needsApproval must be serial")
	}
	if !IsSerial(Annotations{OpenWorld: true, Idempotent: true}, false) {
		t.Fatal("openworld must be serial")
	}
	if IsSerial(Annotations{ReadOnly: true, Idempotent: true}, false) {
		t.Fatal("readonly idempotent should parallel")
	}
}

func TestReadWriteEdit(t *testing.T) {
	ws := testWS(t)
	reg := NewBuiltin(ws)
	ctx := context.Background()
	dir := ws.Roots[0]
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0644)
	res, _ := reg.Invoke(ctx, Call{Name: "read", ArgsJSON: `{"path":"a.txt"}`, CallID: "1"})
	if !res.OK || res.Text != "hello" {
		t.Fatalf("read failed: %+v", res)
	}
	res2, _ := reg.Invoke(ctx, Call{Name: "write", ArgsJSON: `{"path":"b.txt","content":"hi"}`, CallID: "2"})
	if !res2.OK {
		t.Fatalf("write failed: %+v", res2)
	}
	res3, _ := reg.Invoke(ctx, Call{Name: "edit", ArgsJSON: `{"path":"b.txt","oldString":"hi","newString":"yo"}`, CallID: "3"})
	if !res3.OK {
		t.Fatalf("edit failed: %+v", res3)
	}
	// escape
	res4, _ := reg.Invoke(ctx, Call{Name: "read", ArgsJSON: `{"path":"../evil"}`, CallID: "4"})
	if res4.OK {
		t.Fatal("escape should fail")
	}
}

func TestTruncate(t *testing.T) {
	big := ""
	for i := 0; i < 70000; i++ {
		big += "x"
	}
	out, trunc := Truncate(big)
	if !trunc || len(out) >= len(big) {
		t.Fatal("should truncate")
	}
}
