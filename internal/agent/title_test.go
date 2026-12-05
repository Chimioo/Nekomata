package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

// titledFake is a scripted provider that is not the built-in "fake" family,
// so GenerateTitle exercises the model-summary path instead of the local
// fallback.
type titledFake struct {
	provider.FakeProvider
}

func (f *titledFake) Family() string { return "test" }

func titleHarness(t *testing.T, title, reply string) (*Runtime, string, *[]map[string]any) {
	t.Helper()
	st, _ := store.OpenMemory()
	ctx := context.Background()
	_ = st.CreateProject(ctx, "p", "P", ".")
	th := domain.Thread{
		ID: string(domain.NewID()), ProjectID: "p", Title: title,
		MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1,
	}
	if err := st.CreateThread(ctx, th); err != nil {
		t.Fatal(err)
	}
	hub := &provider.FakeHub{P: &titledFake{FakeProvider: provider.FakeProvider{Text: reply}}}
	rt := New(st, ctxeng.New(st), hub, tool.NewDynamic())
	events := &[]map[string]any{}
	rt.EventSink = func(threadID, method string, params map[string]any) {
		if method == "thread/updated" {
			*events = append(*events, params)
		}
	}
	return rt, th.ID, events
}

func TestGenerateTitleReplacesPlaceholder(t *testing.T) {
	rt, tid, events := titleHarness(t, "New thread", "Fix login flow")
	ctx := context.Background()
	_, _ = rt.st.AppendItem(ctx, domain.Item{
		ID: string(domain.NewID()), ThreadID: tid, Kind: domain.KindUserMessage,
		Origin: domain.OriginUser, ModelRole: domain.RoleUser, Status: "completed",
		Vis:     int(domain.VisModel | domain.VisUI),
		Payload: map[string]any{"text": "Please fix the login redirect bug"}, CreatedAt: 1,
	})
	_, _ = rt.st.AppendItem(ctx, domain.Item{
		ID: string(domain.NewID()), ThreadID: tid, Kind: domain.KindAssistantMessage,
		Origin: domain.OriginModel, ModelRole: domain.RoleAssistant, Status: "completed",
		Vis:     int(domain.VisModel | domain.VisUI),
		Payload: map[string]any{"text": "I updated the callback handler."}, CreatedAt: 2,
	})

	title, err := rt.GenerateTitle(ctx, tid, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if title != "Fix login flow" {
		t.Fatalf("title = %q", title)
	}
	th, err := rt.st.GetThread(ctx, tid)
	if err != nil || th.Title != title {
		t.Fatalf("stored title = %q, %v", th.Title, err)
	}
	if len(*events) != 1 {
		t.Fatalf("expected one thread/updated event, got %d", len(*events))
	}
	if (*events)[0]["title"] != title {
		t.Fatalf("event title = %v", (*events)[0]["title"])
	}
}

func TestGenerateTitleKeepsCustomTitleUnlessForced(t *testing.T) {
	rt, tid, _ := titleHarness(t, "My hand-picked title", "Model title")
	ctx := context.Background()
	_, _ = rt.st.AppendItem(ctx, domain.Item{
		ID: string(domain.NewID()), ThreadID: tid, Kind: domain.KindUserMessage,
		Origin: domain.OriginUser, ModelRole: domain.RoleUser, Status: "completed",
		Vis:     int(domain.VisModel | domain.VisUI),
		Payload: map[string]any{"text": "hello"}, CreatedAt: 1,
	})
	title, err := rt.GenerateTitle(ctx, tid, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if title != "My hand-picked title" {
		t.Fatalf("auto call overwrote custom title: %q", title)
	}
	title, err = rt.GenerateTitle(ctx, tid, "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if title != "Model title" {
		t.Fatalf("forced title = %q", title)
	}
}

func TestGenerateTitleFallbackWithoutProviderText(t *testing.T) {
	rt, tid, _ := titleHarness(t, "untitled", "")
	ctx := context.Background()
	_, _ = rt.st.AppendItem(ctx, domain.Item{
		ID: string(domain.NewID()), ThreadID: tid, Kind: domain.KindUserMessage,
		Origin: domain.OriginUser, ModelRole: domain.RoleUser, Status: "completed",
		Vis:     int(domain.VisModel | domain.VisUI),
		Payload: map[string]any{"text": "Add workspace support to the sidebar"}, CreatedAt: 1,
	})
	title, err := rt.GenerateTitle(ctx, tid, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if title != "Add workspace support to the sidebar" {
		t.Fatalf("fallback title = %q", title)
	}
}

func TestAutoTitleAfterFirstTurn(t *testing.T) {
	rt, tid, _ := titleHarness(t, "untitled", "")
	ctx := context.Background()
	if _, err := rt.StartTurn(ctx, tid, "Refactor the gateway scope matrix", StartOpts{ProviderID: "fake", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		th, err := rt.st.GetThread(ctx, tid)
		if err != nil {
			t.Fatal(err)
		}
		if !isPlaceholderTitle(th.Title) {
			if !strings.Contains(th.Title, "Refactor the gateway") {
				t.Fatalf("unexpected auto title: %q", th.Title)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("auto title did not run")
}

func TestServiceGenerateThreadTitle(t *testing.T) {
	svc := testWorkspaceService(t, t.TempDir())
	ctx := context.Background()
	th, err := svc.CreateThread("default", "New thread")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = svc.R.st.AppendItem(ctx, domain.Item{
		ID: string(domain.NewID()), ThreadID: th.ID, Kind: domain.KindUserMessage,
		Origin: domain.OriginUser, ModelRole: domain.RoleUser, Status: "completed",
		Vis:     int(domain.VisModel | domain.VisUI),
		Payload: map[string]any{"text": "Explain the workspace manager"}, CreatedAt: 1,
	})
	updated, err := svc.GenerateThreadTitle(th.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Title != "Explain the workspace manager" {
		t.Fatalf("service title = %q", updated.Title)
	}
}
