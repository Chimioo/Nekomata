package eval

import (
	"context"
	"testing"

	"nekomata/internal/ctxeng"
	"nekomata/internal/memory"
	"nekomata/internal/provider"
)

// TestOfflineSuite is the CI-safe nightly-eval baseline: fixed corpus,
// scripted tools, scripted summarizer. All cases must pass; thresholds live
// in the cases (Plan 17 §5: evals never block merges on live-model flake,
// and here everything is fake).
func TestOfflineSuite(t *testing.T) {
	ctx := context.Background()
	pricer := provider.NewPricer()
	pricer.Set("eval-model", provider.Price{InputPerMTok: 1000000, OutputPerMTok: 2000000})

	rep := Suite(ctx, "offline-baseline",
		[]RecallCase{{
			Name: "recall-deploy", Scope: memory.ScopeProject, ScopeID: "p1",
			Corpus: []CorpusDoc{
				{Kind: "fact", Content: "the deploy pipeline is green today"},
				{Kind: "fact", Content: "dinner recipe with basil and tomato"},
				{Kind: "fact", Content: "deploy checklist lives in the runbook"},
			},
			Query: "deploy pipeline", Limit: 10, K: 3,
			Want: []int{0, 2}, Min: 0.5,
		}},
		[]AgentCase{{
			Name:  "tools-mixed",
			Tools: map[string]bool{"read": true, "flaky": false},
			Script: []ToolScript{{Calls: []provider.ToolCallFrag{
				{CallID: "c1", Name: "read", ArgsJSON: `{}`},
				{CallID: "c2", Name: "flaky", ArgsJSON: `{}`},
			}}},
			MinSuccess: 0.5, Pricer: pricer, Model: "eval-model",
		}},
		[]CompressionCase{{
			Name: "l2-candidates",
			Seed: []string{"alpha one", "alpha two", "alpha three", "alpha four", "beta tail one", "beta tail two"},
			Summary: "thread summary", Notes: []string{"n1"},
			Candidates:  []ctxeng.MemoryCandidate{{Scope: "session", Kind: "fact", Content: "c1"}},
			WantVariant: "full", WantMinCand: 1,
		}},
	)
	if !rep.OK() {
		for _, c := range rep.Cases {
			t.Logf("%s/%s pass=%v: %s", c.Kind, c.Name, c.Pass, c.Detail)
		}
		t.Fatalf("offline suite must be green: %+v", rep)
	}
	if rep.Pass != 3 {
		t.Fatalf("expected 3 passing cases, got %+v", rep)
	}
	for _, c := range rep.Cases {
		if len(c.Metrics) == 0 {
			t.Fatalf("case %s must report metrics", c.Name)
		}
	}
}
