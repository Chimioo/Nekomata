package provider

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// Price holds per-1M-token rates in micro-USD (1e-6 USD), integer math per
// Plan 00 §3.4 (no floats on the money path).
type Price struct {
	InputPerMTok     int64
	OutputPerMTok    int64
	CacheReadPerMTok int64
	// ContextWindow optionally overrides the compaction window (tokens) for
	// Plan 05 §5.1 priority: ModelCaps > pricing.toml > Config default.
	// Zero means unset.
	ContextWindow int64
}

// Pricer maps model names to prices (Plan 08 §5: provider/pricing.toml,
// configurable; unknown models cost 0 and report unpriced).
// The zero Pricer prices nothing; use NewPricer.
type Pricer struct {
	mu      sync.RWMutex
	byModel map[string]Price
}

func NewPricer() *Pricer { return &Pricer{byModel: map[string]Price{}} }

// Set installs one model price programmatically (tests/wiring).
func (p *Pricer) Set(model string, pr Price) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.byModel == nil {
		p.byModel = map[string]Price{}
	}
	p.byModel[model] = pr
}

// LoadTOML parses the pricing file and replaces the table atomically. The
// supported subset is section headers plus integer pairs:
//
//	[models."deepseek-chat"]
//	input_per_mtok = 140000
//	output_per_mtok = 280000
//	cache_read_per_mtok = 14000   # optional, default 0
//	context_window = 64000        # optional, tokens; Plan 05 §5.1 override
//
// Unknown sections/keys are ignored; comments start with '#'. Any malformed
// line fails the whole load and leaves the previous table untouched.
func (p *Pricer) LoadTOML(data string) error {
	table := map[string]Price{}
	var cur *string
	inSection := false
	set := func(model, key string, v int64) {
		pr := table[model]
		switch key {
		case "input_per_mtok":
			pr.InputPerMTok = v
		case "output_per_mtok":
			pr.OutputPerMTok = v
		case "cache_read_per_mtok":
			pr.CacheReadPerMTok = v
		case "context_window":
			pr.ContextWindow = v
		default:
			return
		}
		table[model] = pr
	}
	for ln, line := range strings.Split(data, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasPrefix(t, "[") {
			if !strings.HasSuffix(t, "]") {
				return fmt.Errorf("pricing line %d: unterminated section", ln+1)
			}
			head := strings.TrimSpace(t[1 : len(t)-1])
			inSection = true
			model, ok := strings.CutPrefix(head, "models.")
			if !ok {
				cur = nil
				continue
			}
			model = strings.TrimSpace(model)
			model = strings.Trim(model, `"'`)
			if model == "" {
				return fmt.Errorf("pricing line %d: empty model name", ln+1)
			}
			if _, dup := table[model]; dup {
				return fmt.Errorf("pricing line %d: duplicate model %q", ln+1, model)
			}
			m := model
			cur = &m
			table[model] = Price{}
			continue
		}
		kv := strings.SplitN(t, "=", 2)
		if len(kv) != 2 {
			return fmt.Errorf("pricing line %d: expected key = value", ln+1)
		}
		if cur == nil {
			if !inSection {
				return fmt.Errorf("pricing line %d: pair outside [models.*]", ln+1)
			}
			continue // pairs under unknown sections are ignored
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		val := strings.TrimSpace(kv[1])
		if i := strings.Index(val, "#"); i >= 0 {
			val = strings.TrimSpace(val[:i])
		}
		val = strings.ReplaceAll(val, "_", "")
		v, err := strconv.ParseInt(val, 10, 64)
		if err != nil || v < 0 {
			return fmt.Errorf("pricing line %d: bad integer %q", ln+1, strings.TrimSpace(kv[1]))
		}
		set(*cur, key, v)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.byModel = table
	return nil
}

func (p *Pricer) lookup(model, providerID string) (Price, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if pr, ok := p.byModel[model]; ok {
		return pr, true
	}
	if providerID != "" {
		if pr, ok := p.byModel[providerID+"/"+model]; ok {
			return pr, true
		}
	}
	return Price{}, false
}

// Priced reports whether model has a table entry.
func (p *Pricer) Priced(model, providerID string) bool {
	if p == nil {
		return false
	}
	_, ok := p.lookup(model, providerID)
	return ok
}

// Window returns the pricing-table context window override (tokens).
func (p *Pricer) Window(model, providerID string) (int64, bool) {
	if p == nil {
		return 0, false
	}
	pr, ok := p.lookup(model, providerID)
	if !ok || pr.ContextWindow <= 0 {
		return 0, false
	}
	return pr.ContextWindow, true
}

// ResolveWindow implements the Plan 05 §5.1 window priority:
// ModelCaps.Context > pricing.toml context_window > Config default.
// Non-positive results fall through; def <= 0 yields the engine default.
func ResolveWindow(caps ModelCaps, pricer *Pricer, model, providerID string, def int64) int64 {
	if caps.Context > 0 {
		return int64(caps.Context)
	}
	if w, ok := pricer.Window(model, providerID); ok {
		return w
	}
	if def > 0 {
		return def
	}
	return 128000
}

// Cost returns floored micro-USD for one usage sample. Unknown models cost 0
// with priced=false (caller marks unpriced:true, Plan 08 §5).
func (p *Pricer) Cost(model, providerID string, u Usage) (micro int64, priced bool) {
	if p == nil {
		return 0, false
	}
	pr, ok := p.lookup(model, providerID)
	if !ok {
		return 0, false
	}
	const perM = int64(1000000)
	return u.InTok*pr.InputPerMTok/perM +
		u.OutTok*pr.OutputPerMTok/perM +
		u.CacheRead*pr.CacheReadPerMTok/perM, true
}
