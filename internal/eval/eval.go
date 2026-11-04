package eval

// Offline nightly-eval harness stub (Plan 17 §5: compression QA, memory
// recall, recall@k fixed corpus, tool success rate, cost/latency baselines).
// All cases run deterministically on fakes (CI-safe); live providers can be
// injected later by constructing the same cases with real hubs. The harness
// never blocks merges: thresholds live in the cases, not in CI gates.
import (
	"context"
	"fmt"
	"sort"
	"time"

	"nekomata/internal/agent"
	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/memory"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

// CaseReport is one evaluated case.
type CaseReport struct {
	Name    string         `json:"name"`
	Kind    string         `json:"kind"`
	Pass    bool           `json:"pass"`
	Detail  string         `json:"detail"`
	Metrics map[string]any `json:"metrics"`
}

// Report is the suite outcome (JSON-serializable for nightly artifacts).
type Report struct {
	Suite string       `json:"suite"`
	At    int64        `json:"at_ms"`
	Cases []CaseReport `json:"cases"`
	Pass  int          `json:"pass"`
	Fail  int          `json:"fail"`
}

func (r *Report) add(c CaseReport) {
	r.Cases = append(r.Cases, c)
	if c.Pass {
		r.Pass++
	} else {
		r.Fail++
	}
}

func (r *Report) OK() bool { return r.Fail == 0 }

// CorpusDoc is one fixed retrieval-corpus entry.
type CorpusDoc struct {
	Kind    string
	Content string
}

// RecallCase measures recall@k over a fixed corpus (Plan 17 §5).
type RecallCase struct {
	Name    string
	Scope   memory.Scope
	ScopeID string
	Corpus  []CorpusDoc
	Query   string
	Limit   int
	K       int
	Want    []int // corpus indexes relevant to Query
	Min     float64
}

// RunRecall writes the corpus to an isolated in-memory memory service,
// retrieves, and scores recall@k.
func RunRecall(ctx context.Context, c RecallCase) CaseReport {
	m := memory.NewService()
	ids := make([]string, 0, len(c.Corpus))
	for _, d := range c.Corpus {
		e, err := m.Write(c.Scope, c.ScopeID, d.Kind, d.Content)
		if err != nil {
			return CaseReport{Name: c.Name, Kind: "recall", Detail: "write: " + err.Error()}
		}
		ids = append(ids, e.ID)
	}
	limit := c.Limit
	if limit <= 0 {
		limit = 20
	}
	got, err := m.SearchContext(ctx, c.Scope, c.ScopeID, c.Query, limit)
	if err != nil {
		return CaseReport{Name: c.Name, Kind: "recall", Detail: "search: " + err.Error()}
	}
	k := c.K
	if k <= 0 || k > len(got) {
		k = len(got)
	}
	want := map[string]bool{}
	for _, i := range c.Want {
		if i >= 0 && i < len(ids) {
			want[ids[i]] = true
		}
	}
	hits := 0
	for i := 0; i < k; i++ {
		if want[got[i].ID] {
			hits++
		}
	}
	recall := 0.0
	if len(want) > 0 {
		recall = float64(hits) / float64(len(want))
	}
	return CaseReport{
		Name: c.Name, Kind: "recall", Pass: recall >= c.Min,
		Detail:  fmt.Sprintf("recall@%d=%.2f hits=%d/%d", k, recall, hits, len(want)),
		Metrics: map[string]any{"recall": recall, "hits": hits, "want": len(want), "k": k},
	}
}

// ToolScript is the per-step model tool-call script for an agent case.
type ToolScript struct {
	Calls []provider.ToolCallFrag
	Text  string // emitted when the script is exhausted
	Usage *provider.Usage
}

// AgentCase measures tool success rate over a scripted turn (Plan 17 §5).
type AgentCase struct {
	Name       string
	Tools      map[string]bool // tool name -> handler succeeds?
	Script     []ToolScript
	MinSuccess float64
	Pricer     *provider.Pricer
	Model      string
}

type scriptProvider struct {
	steps []ToolScript
	n     int
}

func (s *scriptProvider) Stream(ctx context.Context, req provider.ModelRequest) (<-chan provider.StreamEvent, error) {
	idx := s.n
	s.n++
	ch := make(chan provider.StreamEvent, 16)
	go func() {
		defer close(ch)
		if idx < len(s.steps) {
			st := s.steps[idx]
			if st.Text != "" {
				ch <- provider.StreamEvent{Kind: "text_delta", Text: st.Text}
			}
			for _, tc := range st.Calls {
				tc := tc
				ch <- provider.StreamEvent{Kind: "tool_call_done", CallID: tc.CallID, ToolCall: &tc}
			}
			if st.Usage != nil {
				ch <- provider.StreamEvent{Kind: "usage", Usage: st.Usage}
			} else {
				ch <- provider.StreamEvent{Kind: "usage", Usage: &provider.Usage{InTok: 100, OutTok: 50}}
			}
		} else {
			ch <- provider.StreamEvent{Kind: "text_delta", Text: "done"}
			ch <- provider.StreamEvent{Kind: "usage", Usage: &provider.Usage{InTok: 100, OutTok: 50}}
		}
		ch <- provider.StreamEvent{Kind: "done"}
	}()
	return ch, nil
}

func (s *scriptProvider) Capabilities(string) provider.ModelCaps {
	return provider.ModelCaps{Context: 128000, MaxOutput: 4096, ToolUse: true}
}
func (s *scriptProvider) Family() string { return "fake" }

// RunAgent executes the scripted turn and scores tool-call success.
func RunAgent(ctx context.Context, c AgentCase) CaseReport {
	st, err := store.OpenMemory()
	if err != nil {
		return CaseReport{Name: c.Name, Kind: "agent", Detail: "store: " + err.Error()}
	}
	defer st.Close()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	reg := tool.NewDynamic()
	for name, succeed := range c.Tools {
		ok := succeed
		_ = reg.Register(tool.Tool{Name: name, Description: name}, func(_ context.Context, call tool.Call) (tool.Result, error) {
			if !ok {
				return tool.Result{CallID: call.CallID, Name: call.Name, OK: false, Error: "scripted failure"}, nil
			}
			return tool.Result{CallID: call.CallID, Name: call.Name, OK: true, Text: "ok"}, nil
		})
	}
	var steps []ToolScript
	for _, s := range c.Script {
		steps = append(steps, ToolScript{Calls: s.Calls, Text: s.Text, Usage: s.Usage})
	}
	hub := &provider.FakeHub{P: &scriptProvider{steps: steps}}
	rt := agent.New(st, ctxeng.New(st), hub, reg)
	rt.PermMode = "auto"
	rt.Pricer = c.Pricer
	model := c.Model
	if model == "" {
		model = "eval-model"
	}
	if _, err := rt.StartTurn(ctx, tid, "eval go", agent.StartOpts{ProviderID: "fake", Model: model}); err != nil {
		return CaseReport{Name: c.Name, Kind: "agent", Detail: "turn: " + err.Error()}
	}
	items, _ := st.ListItems(ctx, tid, 0, 4000)
	ok, total := 0, 0
	var cost int64
	var stepsTaken int
	for _, it := range items {
		if it.Kind == domain.KindToolResult {
			total++
			if v, _ := it.Payload["ok"].(bool); v {
				ok++
			}
		}
		if it.Kind == domain.KindTurnStats {
			if tk, ok := it.Payload["tokens"].(map[string]any); ok {
				_ = tk
			}
			stepsTaken++
		}
	}
	rows, _ := st.ListUsage(ctx, tid, 100)
	for _, u := range rows {
		cost += u.CostMicro
	}
	rate := 0.0
	if total > 0 {
		rate = float64(ok) / float64(total)
	}
	return CaseReport{
		Name: c.Name, Kind: "agent", Pass: rate >= c.MinSuccess && total > 0,
		Detail:  fmt.Sprintf("tool success=%.2f ok=%d/%d", rate, ok, total),
		Metrics: map[string]any{"success_rate": rate, "ok": ok, "total": total, "cost_micro": cost, "turns": stepsTaken},
	}
}

// CompressionCase checks the L2 path end to end (Plan 17 §5 compression QA).
type CompressionCase struct {
	Name        string
	Seed        []string // user messages; assistant mirrors are synthesized
	Summary     string
	Notes       []string
	Candidates  []ctxeng.MemoryCandidate
	WantVariant string
	WantMinCand int
}

// RunCompression seeds two turns, compacts with a scripted summarizer, and
// verifies variant + candidate sink delivery.
func RunCompression(ctx context.Context, c CompressionCase) CaseReport {
	st, err := store.OpenMemory()
	if err != nil {
		return CaseReport{Name: c.Name, Kind: "compression", Detail: "store: " + err.Error()}
	}
	defer st.Close()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	_ = st.CreateTurn(ctx, store.Turn{ID: "t1", ThreadID: tid, Status: "completed", StartedAt: 1})
	_ = st.CreateTurn(ctx, store.Turn{ID: "t2", ThreadID: tid, Status: "completed", StartedAt: 2})
	for i, text := range c.Seed {
		turn := "t1"
		if i >= len(c.Seed)-2 {
			turn = "t2"
		}
		if _, err := st.AppendItem(ctx, store.Item{
			ThreadID: tid, TurnID: &turn,
			Kind: domain.KindUserMessage, Origin: domain.OriginUser,
			ModelRole: domain.RoleUser, Vis: 15, Status: "completed",
			Payload: map[string]any{"text": text},
		}); err != nil {
			return CaseReport{Name: c.Name, Kind: "compression", Detail: "seed: " + err.Error()}
		}
	}
	var sunk []ctxeng.MemoryCandidate
	e := ctxeng.New(st)
	e.SetCompactOptions(ctxeng.CompactOptions{
		SummarizerWithCandidates: func(context.Context, string) (string, []string, []ctxeng.MemoryCandidate, []string, error) {
			return c.Summary, c.Notes, c.Candidates, nil, nil
		},
		CandidateSink: func(_ string, cands []ctxeng.MemoryCandidate) { sunk = append(sunk, cands...) },
	})
	it, err := e.CompactNow(tid, "")
	if err != nil {
		return CaseReport{Name: c.Name, Kind: "compression", Detail: "compact: " + err.Error()}
	}
	variant, _ := it.Payload["variant"].(string)
	pass := variant == c.WantVariant && len(sunk) >= c.WantMinCand
	return CaseReport{
		Name: c.Name, Kind: "compression", Pass: pass,
		Detail:  fmt.Sprintf("variant=%s candidates=%d", variant, len(sunk)),
		Metrics: map[string]any{"variant": variant, "candidates": len(sunk)},
	}
}

// Suite runs recall + agent + compression cases and summarizes.
func Suite(ctx context.Context, name string, recalls []RecallCase, agents []AgentCase, comps []CompressionCase) Report {
	rep := Report{Suite: name, At: time.Now().UTC().UnixMilli()}
	for _, c := range recalls {
		rep.add(RunRecall(ctx, c))
	}
	for _, c := range agents {
		rep.add(RunAgent(ctx, c))
	}
	for _, c := range comps {
		rep.add(RunCompression(ctx, c))
	}
	sort.Slice(rep.Cases, func(i, j int) bool { return rep.Cases[i].Name < rep.Cases[j].Name })
	return rep
}
