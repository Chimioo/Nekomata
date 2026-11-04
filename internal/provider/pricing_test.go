package provider

import (
	"testing"
)

func TestPricingLoadAndCost(t *testing.T) {
	p := NewPricer()
	err := p.LoadTOML(`
# comment
[models."deepseek-chat"]
input_per_mtok = 140_000
output_per_mtok = 280000  # trailing comment
cache_read_per_mtok = 14000

[models.fake-1]
input_per_mtok = 1000000
output_per_mtok = 2000000

[other.ignored]
x = 1
unknown_key = 5
`)
	if err != nil {
		t.Fatal(err)
	}
	micro, priced := p.Cost("deepseek-chat", "deepseek", Usage{InTok: 1000000, OutTok: 500000, CacheRead: 1000000})
	if !priced {
		t.Fatal("known model must be priced")
	}
	// 1M*140000/1M + 0.5M*280000/1M + 1M*14000/1M = 140000+140000+14000.
	if micro != 294000 {
		t.Fatalf("cost math: got %d want 294000", micro)
	}
	if micro, priced := p.Cost("deepseek-chat", "other-provider", Usage{InTok: 2}); !priced || micro != 0 {
		// floor: 2*140000/1e6 = 0, still priced.
		t.Fatalf("floor behavior: %d %v", micro, priced)
	}
	if _, priced := p.Cost("unknown-model", "p", Usage{InTok: 100}); priced {
		t.Fatal("unknown model must be unpriced")
	}
	if !p.Priced("fake-1", "") || p.Priced("nope", "") {
		t.Fatal("Priced mismatch")
	}
}

func TestPricingProviderScopedFallback(t *testing.T) {
	p := NewPricer()
	p.Set("acme/gpt-x", Price{InputPerMTok: 1000000, OutputPerMTok: 1000000})
	if micro, ok := p.Cost("gpt-x", "acme", Usage{InTok: 1000000}); !ok || micro != 1000000 {
		t.Fatalf("provider/model fallback: %d %v", micro, ok)
	}
	// Exact model entry wins over provider-scoped entry.
	p.Set("gpt-x", Price{InputPerMTok: 2000000})
	if micro, _ := p.Cost("gpt-x", "acme", Usage{InTok: 1000000}); micro != 2000000 {
		t.Fatalf("exact match must win: %d", micro)
	}
}

func TestPricingLoadRejects(t *testing.T) {
	p := NewPricer()
	p.Set("keep", Price{InputPerMTok: 1})
	for _, bad := range []string{
		"[models.x\n",
		"input_per_mtok = 1\n",
		"[models.\"\"]\ninput_per_mtok = 1\n",
		"[models.a]\n[models.a]\ninput_per_mtok = 1\n",
		"[models.a]\ninput_per_mtok = -1\n",
		"[models.a]\ninput_per_mtok = 1.5\n",
		"[models.a]\nno-equals-here\n",
	} {
		if err := p.LoadTOML(bad); err == nil {
			t.Fatalf("must reject %q", bad)
		}
	}
	// Failed loads leave the previous table untouched.
	if !p.Priced("keep", "") {
		t.Fatal("previous table must survive failed load")
	}
}
