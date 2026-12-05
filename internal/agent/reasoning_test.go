package agent

import (
	"context"
	"sync"
	"testing"

	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/provider"
	"nekomata/internal/store"
)

func TestStartTurnStreamsAndPersistsReasoningWithConsistentID(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "default", "default", ".")
	th := domain.Thread{ID: string(domain.NewID()), ProjectID: "default", Title: "think-test"}
	if err := st.CreateThread(ctx, th); err != nil {
		t.Fatal(err)
	}

	fp := &provider.FakeProvider{
		Reasoning: "First think about A, then verify B.",
		Text:      "Here is the answer.",
		Usage:     &provider.Usage{InTok: 20, OutTok: 15, ReasoningTok: 9},
	}
	rt := New(st, ctxeng.New(st), &provider.FakeHub{P: fp}, nil)
	rt.AutoTitle = false

	var mu sync.Mutex
	var deltaReasoningID, completedReasoningID string
	var deltaReasoningText string
	rt.SetEventSink(func(threadID, method string, params map[string]any) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "item/delta":
			if params["kind"] == "reasoning" {
				deltaReasoningID, _ = params["item_id"].(string)
				if d, ok := params["delta"].(string); ok {
					deltaReasoningText += d
				}
			}
		case "item/completed":
			if it, ok := params["item"].(domain.Item); ok && it.Kind == domain.KindReasoning {
				completedReasoningID = it.ID
			}
		}
	})

	_, err = rt.StartTurn(ctx, th.ID, "explain", StartOpts{
		ProviderID:      "fake",
		Model:           "fake-1",
		ReasoningEffort: "high",
	})
	if err != nil {
		t.Fatal(err)
	}

	if fp.LastReq.ReasoningEffort != "high" {
		t.Fatalf("expected ReasoningEffort=high in ModelRequest, got %q", fp.LastReq.ReasoningEffort)
	}
	if deltaReasoningID == "" || completedReasoningID == "" {
		t.Fatalf("missing reasoning IDs: delta=%q completed=%q", deltaReasoningID, completedReasoningID)
	}
	if deltaReasoningID != completedReasoningID {
		t.Fatalf("streaming reasoning item_id %q must match completed item ID %q", deltaReasoningID, completedReasoningID)
	}
	if deltaReasoningText != fp.Reasoning {
		t.Fatalf("reasoning delta text mismatch: got %q want %q", deltaReasoningText, fp.Reasoning)
	}

	// Verify multi-turn ctxeng folds persisted reasoning onto the assistant WireMsg.
	items, err := st.ListItems(ctx, th.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	nextReq, err := ctxeng.New(st).BuildRequest(th.ID, items, ctxeng.BuildOpts{
		Caps:           provider.ModelCaps{Reasoning: true},
		ProviderFamily: "fake",
	})
	if err != nil {
		t.Fatal(err)
	}
	foundFolded := false
	for _, m := range nextReq.Messages {
		if m.Role == "assistant" && m.Reasoning == fp.Reasoning && m.Text == fp.Text {
			foundFolded = true
		}
	}
	if !foundFolded {
		t.Fatalf("expected reasoning folded into assistant WireMsg, got %+v", nextReq.Messages)
	}
}
