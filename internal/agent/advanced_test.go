package agent

import (
	"context"
	"testing"
	"time"

	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

type recordingBroker struct {
	asked   int
	approve bool
}

func (b *recordingBroker) RequestApproval(ctx context.Context, threadID, toolName string, req map[string]any) (bool, error) {
	b.asked++
	return b.approve, nil
}

type slowProvider struct{}

func (s *slowProvider) Stream(ctx context.Context, req provider.ModelRequest) (<-chan provider.StreamEvent, error) {
	ch := make(chan provider.StreamEvent)
	go func() {
		defer close(ch)
		ch <- provider.StreamEvent{Kind: "text_delta", Text: "partial"}
		<-ctx.Done()
	}()
	return ch, nil
}
func (s *slowProvider) Capabilities(string) provider.ModelCaps {
	return provider.ModelCaps{Context: 1000, ToolUse: true}
}
func (s *slowProvider) Family() string { return "fake" }

func makeRuntime(t *testing.T, p provider.Provider, tc []provider.ToolCallFrag) (*Runtime, string) {
	t.Helper()
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	hub := &provider.FakeHub{P: p}
	if fake, ok := p.(*provider.FakeProvider); ok && tc != nil {
		fake.ToolCalls = tc
	}
	tools := tool.NewStatic([]tool.Tool{{Name: "echo", Description: "echo"}}, func(ctx context.Context, c tool.Call) (tool.Result, error) {
		return tool.Result{CallID: c.CallID, Name: c.Name, OK: true, Text: "ran:" + c.ArgsJSON}, nil
	})
	return New(st, ctxeng.New(st), hub, tools), tid
}

func TestApprovalBrokerGrantsTool(t *testing.T) {
	rt, tid := makeRuntime(t, &provider.FakeProvider{Text: "done"}, []provider.ToolCallFrag{{CallID: "c1", Name: "echo", ArgsJSON: `{"x":1}`}})
	rt.PermMode = "ask"
	br := &recordingBroker{approve: true}
	rt.Approver = br
	if _, err := rt.StartTurn(context.Background(), tid, "go", StartOpts{ProviderID: "fake", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if br.asked != 1 {
		t.Fatalf("expected one approval request, got %d", br.asked)
	}
	items, _ := rt.st.ListItems(context.Background(), tid, 0, 100)
	found := false
	for _, it := range items {
		if it.Kind == domain.KindToolResult {
			found = true
			if ok, _ := it.Payload["ok"].(bool); !ok {
				t.Fatalf("tool result should be ok: %+v", it.Payload)
			}
		}
	}
	if !found {
		t.Fatal("no tool result")
	}
}

func TestApprovalDeniedBlocksTool(t *testing.T) {
	rt, tid := makeRuntime(t, &provider.FakeProvider{Text: "done"}, []provider.ToolCallFrag{{CallID: "c1", Name: "echo", ArgsJSON: `{}`}})
	rt.PermMode = "ask"
	br := &recordingBroker{approve: false}
	rt.Approver = br
	if _, err := rt.StartTurn(context.Background(), tid, "go", StartOpts{ProviderID: "fake", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	items, _ := rt.st.ListItems(context.Background(), tid, 0, 100)
	for _, it := range items {
		if it.Kind == domain.KindToolResult {
			if ok, _ := it.Payload["ok"].(bool); ok {
				t.Fatal("denied tool should not report ok")
			}
			if e, _ := it.Payload["error"].(string); e == "" {
				t.Fatal("denied tool needs error")
			}
		}
	}
}

func TestInterruptCancelsTurn(t *testing.T) {
	rt, tid := makeRuntime(t, &slowProvider{}, nil)
	done := make(chan error, 1)
	go func() {
		_, err := rt.StartTurn(context.Background(), tid, "go", StartOpts{ProviderID: "fake", Model: "m"})
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	if err := rt.Interrupt(context.Background(), tid); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("interrupt should end cleanly: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("turn did not stop after interrupt")
	}
	turns, _ := rt.st.ListTurns(context.Background(), tid)
	if len(turns) != 1 || turns[0].Status != "cancelled" {
		t.Fatalf("turn status: %+v", turns)
	}
}

func TestSteerQueuedAtStepBoundary(t *testing.T) {
	rt, tid := makeRuntime(t, &provider.FakeProvider{Text: "done"}, nil)
	if err := rt.Steer(context.Background(), tid, "change direction"); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.StartTurn(context.Background(), tid, "go", StartOpts{ProviderID: "fake", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	items, _ := rt.st.ListItems(context.Background(), tid, 0, 100)
	found := false
	for _, it := range items {
		if it.Kind == domain.KindSteering {
			found = true
		}
	}
	if !found {
		t.Fatal("steering item not persisted")
	}
}
