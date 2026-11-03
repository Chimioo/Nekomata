package gateway

import (
	"testing"
	"time"
)

// recordingCore mirrors approvals into memory like the sqlite store would.
type recordingCore struct {
	stubCore
	created map[string]map[string]any
	cas     map[string]string
}

func (r *recordingCore) CreateApproval(id, threadID, tool, kind string, req map[string]any) error {
	if r.created == nil {
		r.created = map[string]map[string]any{}
	}
	r.created[id] = req
	return nil
}

func (r *recordingCore) CASApproval(id, from, to string, resp map[string]any) (bool, error) {
	if r.cas == nil {
		r.cas = map[string]string{}
	}
	if _, dup := r.cas[id]; dup {
		return false, nil
	}
	r.cas[id] = to
	return true, nil
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timeout waiting for async mirror")
}

func TestApprovalPersistMirror(t *testing.T) {
	rc := &recordingCore{}
	gw := New(rc)
	id := gw.approvals.Request("th", "shell", "tool", map[string]any{"cmd": "ls"})
	waitFor(t, func() bool { _, ok := rc.created[id]; return ok })
	won, st := gw.approvals.Respond(id, true, "dev1", map[string]any{"ok": true})
	if !won || st != "approved" {
		t.Fatalf("respond: %v %s", won, st)
	}
	waitFor(t, func() bool { s, ok := rc.cas[id]; return ok && s == "approved" })
	// loser CAS against the mirror fails, matching memory authority
	if ok, _ := rc.CASApproval(id, "pending", "denied", nil); ok {
		t.Fatal("second CAS must lose")
	}
}
