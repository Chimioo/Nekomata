package ctxeng

import (
	"testing"

	"nekomata/internal/domain"
)

func TestRegistryDup(t *testing.T) {
	r := NewRegistry()
	d := domain.FragmentDef{ID: "x", TemplateVer: 1, Render: func(c domain.FragCtx) (string, error) { return "hi", nil }}
	if err := r.Register(d); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(d); err == nil {
		t.Fatal("expected dup error")
	}
	out, err := r.Render("x", domain.FragCtx{})
	if err != nil || out.Text == "" {
		t.Fatal("render failed")
	}
}

func TestProjectForUI(t *testing.T) {
	items := []domain.Item{
		{ID: "1", Seq: 1, Kind: domain.KindNotice, Origin: domain.OriginSystem, ModelRole: domain.RoleNone, Vis: 2, Status: "completed", Payload: map[string]any{"level": "info", "text": "n"}},
		{ID: "2", Seq: 2, Kind: domain.KindUserMessage, Origin: domain.OriginUser, ModelRole: domain.RoleUser, Vis: 15, Status: "completed", Payload: map[string]any{"text": "hi"}},
	}
	nodes := ProjectForUI(items)
	if len(nodes) != 2 {
		t.Fatalf("expected 2, got %d", len(nodes))
	}
}
