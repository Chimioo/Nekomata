package provider

import (
	"testing"
)

func TestResolveWindowPriority(t *testing.T) {
	pricer := NewPricer()
	pricer.Set("m", Price{ContextWindow: 64000})
	// ModelCaps wins over everything.
	if w := ResolveWindow(ModelCaps{Context: 200000}, pricer, "m", "p", 128000); w != 200000 {
		t.Fatalf("caps must win: %d", w)
	}
	// Pricing beats the config default when caps are silent.
	if w := ResolveWindow(ModelCaps{}, pricer, "m", "p", 128000); w != 64000 {
		t.Fatalf("pricing must beat default: %d", w)
	}
	// Provider-scoped entries apply.
	pricer.Set("acme/g", Price{ContextWindow: 32000})
	if w := ResolveWindow(ModelCaps{}, pricer, "g", "acme", 128000); w != 32000 {
		t.Fatalf("provider-scoped window: %d", w)
	}
	// Unknown model falls back to the config default.
	if w := ResolveWindow(ModelCaps{}, pricer, "nope", "p", 48000); w != 48000 {
		t.Fatalf("default fallback: %d", w)
	}
	// Nil pricer is safe.
	if w := ResolveWindow(ModelCaps{}, nil, "m", "p", 48000); w != 48000 {
		t.Fatalf("nil pricer: %d", w)
	}
	// Zero default yields the engine default.
	if w := ResolveWindow(ModelCaps{}, nil, "m", "p", 0); w != 128000 {
		t.Fatalf("engine default: %d", w)
	}
}

func TestPricingWindowTOML(t *testing.T) {
	p := NewPricer()
	if err := p.LoadTOML("[models.big]\ncontext_window = 64_000\ninput_per_mtok = 1\n"); err != nil {
		t.Fatal(err)
	}
	w, ok := p.Window("big", "")
	if !ok || w != 64000 {
		t.Fatalf("window parse: %d %v", w, ok)
	}
	if _, ok := p.Window("big", ""); !ok {
		t.Fatal("window without cost rates must still apply")
	}
	// Zero/negative windows are unset/rejected: zero is ignored, negative fails.
	q := NewPricer()
	if err := q.LoadTOML("[models.z]\ncontext_window = 0\n"); err != nil {
		t.Fatal(err)
	}
	if _, ok := q.Window("z", ""); ok {
		t.Fatal("zero window must be unset")
	}
	if err := q.LoadTOML("[models.n]\ncontext_window = -5\n"); err == nil {
		t.Fatal("negative window must fail")
	}
}
