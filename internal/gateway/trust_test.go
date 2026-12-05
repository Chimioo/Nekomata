package gateway

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"nekomata/api"
	"nekomata/internal/agent"
	"nekomata/internal/ctxeng"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

// A bundled UI subscribes only after thread/create, so the threadless trust
// request used to be lost and every workspace stayed read-only. Attach must
// be able to surface the same pending request, and approval must restore the
// configured permission mode.
func TestEnsureTrustApprovalReusesRequestAndRestoresMode(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "default", "default", ".")
	eng := ctxeng.New(st)
	hub := &provider.FakeHub{P: &provider.FakeProvider{Text: "hi"}}
	rt := agent.New(st, eng, hub, tool.NewStatic(nil, nil))
	rt.PermMode = "readonly"
	svc := &agent.Service{R: rt}
	svc.Fingerprint = "fp-1"
	svc.ConfiguredPermMode = "auto-edit"
	gw := New(svc)

	id1, fp, trusted := gw.ensureTrustApproval("default")
	if trusted {
		t.Fatal("fresh workspace must not be trusted")
	}
	if fp != "fp-1" || id1 == "" {
		t.Fatalf("id=%q fp=%q", id1, fp)
	}
	id2, _, _ := gw.ensureTrustApproval("default")
	if id2 != id1 {
		t.Fatalf("pending trust request not reused: %q != %q", id2, id1)
	}

	if _, rpcErr := gw.Dispatch(ctx, "c1", api.Request{
		JSONRPC: "2.0", ID: "1", Method: "approval/respond",
		Params: map[string]any{"approval_id": id1, "decision": "allow"},
	}); rpcErr != nil {
		t.Fatalf("approval/respond: %v", rpcErr)
	}
	if !svc.Trusted {
		t.Fatal("workspace trust was not recorded")
	}
	if rt.PermMode != "auto-edit" {
		t.Fatalf("read-only mode was not lifted: %q", rt.PermMode)
	}
	if _, _, trusted := gw.ensureTrustApproval("default"); !trusted {
		t.Fatal("approved workspace must report trusted")
	}
}

// The UI subscribes before attach, so attach must deliver the trust request
// over the thread subscription even when thread/create happened earlier.
func TestAttachDeliversPendingTrustApproval(t *testing.T) {
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "default", "default", ".")
	eng := ctxeng.New(st)
	hub := &provider.FakeHub{P: &provider.FakeProvider{Text: "hi"}}
	rt := agent.New(st, eng, hub, tool.NewStatic(nil, nil))
	rt.PermMode = "readonly"
	svc := &agent.Service{R: rt}
	svc.Fingerprint = "fp-2"
	gw := New(svc)

	th, err := svc.CreateThread("default", "t")
	if err != nil {
		t.Fatal(err)
	}
	// Create the pending request as thread/create would.
	if _, _, trusted := gw.ensureTrustApproval("default"); trusted {
		t.Fatal("unexpected trust")
	}
	cs := gw.newConnState("c1")
	gw.conns.Store("c1", cs)
	if _, rpcErr := gw.Dispatch(ctx, "c1", api.Request{
		JSONRPC: "2.0", ID: "1", Method: "thread/attach",
		Params: map[string]any{"thread_id": th.ID},
	}); rpcErr != nil {
		t.Fatalf("attach: %v", rpcErr)
	}

	select {
	case frame := <-cs.out:
		var note api.Notification
		if err := json.Unmarshal(frame, &note); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if note.Method != "approval/request" {
			t.Fatalf("method=%q", note.Method)
		}
		if note.Params["kind"] != "trust" || note.Params["thread_id"] != th.ID {
			t.Fatalf("params=%v", note.Params)
		}
	case <-time.After(time.Second):
		t.Fatal("attach did not deliver a trust approval")
	}
}
