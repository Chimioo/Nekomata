package eval

import (
	"context"
	"fmt"
	"os"
	"strings"

	"nekomata/internal/agent"
	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

// LiveConfig wires the same scenarios at real providers for nightly runs
// (Plan 17 §5: nightly evals). Resolution is env-driven; absent config means
// skip, never fake-live. No credentials are stored: values stay in process.
type LiveConfig struct {
	ProviderID string
	APIType    string
	Model      string
	BaseURL    string
	APIKey     string
}

// LiveConfigFromEnv reads NEKOMATA_EVAL_PROVIDER/MODEL/API_TYPE/BASE_URL/
// API_KEY. The second return is false when nightly runs should skip.
func LiveConfigFromEnv() (LiveConfig, bool) {
	c := LiveConfig{
		ProviderID: firstEnv("NEKOMATA_EVAL_PROVIDER", "eval-live"),
		APIType:    firstEnv("NEKOMATA_EVAL_API_TYPE", "openai-chat"),
		Model:      os.Getenv("NEKOMATA_EVAL_MODEL"),
		BaseURL:    os.Getenv("NEKOMATA_EVAL_BASE_URL"),
		APIKey:     os.Getenv("NEKOMATA_EVAL_API_KEY"),
	}
	if c.Model == "" || c.BaseURL == "" || c.APIKey == "" {
		return LiveConfig{}, false
	}
	return c, true
}

func firstEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// Hub builds a live provider hub. Construction performs no network I/O;
// failures surface at Stream time and fail the case explicitly.
func (c LiveConfig) Hub() (provider.Hub, error) {
	p, err := provider.New(provider.Config{
		ID: c.ProviderID, APIType: c.APIType,
		BaseURL: c.BaseURL, APIKey: c.APIKey, Model: c.Model,
	})
	if err != nil {
		return nil, err
	}
	hub := provider.NewHub()
	hub.Add(c.ProviderID, p, []string{c.Model})
	return hub, nil
}

// LiveAgentCase runs one prompt against a live model and records structural
// invariants only (completion, usage present, cost computed when priced).
// Content assertions stay in the offline suite: live output is
// non-deterministic by design.
type LiveAgentCase struct {
	Name         string
	Message      string
	Tools        []string
	Pricer       *provider.Pricer
	WantMinSteps int
}

// RunLiveAgent executes the case against cfg and reports structure + spend.
func RunLiveAgent(ctx context.Context, cfg LiveConfig, c LiveAgentCase) CaseReport {
	hub, err := cfg.Hub()
	if err != nil {
		return CaseReport{Name: c.Name, Kind: "live-agent", Detail: "hub: " + err.Error()}
	}
	st, err := store.OpenMemory()
	if err != nil {
		return CaseReport{Name: c.Name, Kind: "live-agent", Detail: "store: " + err.Error()}
	}
	defer st.Close()
	_ = st.CreateProject(ctx, "p", "P", ".")
	tid := string(domain.NewID())
	_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
	reg := tool.NewDynamic()
	for _, name := range c.Tools {
		_ = reg.Register(tool.Tool{Name: name, Description: name}, func(_ context.Context, call tool.Call) (tool.Result, error) {
			return tool.Result{CallID: call.CallID, Name: call.Name, OK: true, Text: "live-ok"}, nil
		})
	}
	rt := agent.New(st, ctxeng.New(st), hub, reg)
	rt.PermMode = "auto"
	rt.Pricer = c.Pricer
	msg := c.Message
	if msg == "" {
		msg = "Reply with the word READY and nothing else."
	}
	if _, err := rt.StartTurn(ctx, tid, msg, agent.StartOpts{ProviderID: cfg.ProviderID, Model: cfg.Model}); err != nil {
		return CaseReport{Name: c.Name, Kind: "live-agent", Detail: "turn: " + err.Error()}
	}
	items, _ := st.ListItems(ctx, tid, 0, 4000)
	var assistant, results int
	var inTok, outTok, cost int64
	for _, it := range items {
		switch it.Kind {
		case domain.KindAssistantMessage:
			if t, _ := it.Payload["text"].(string); strings.TrimSpace(t) != "" {
				assistant++
			}
		case domain.KindToolResult:
			results++
		}
	}
	rows, _ := st.ListUsage(ctx, tid, 100)
	for _, u := range rows {
		inTok += u.InTok
		outTok += u.OutTok
		cost += u.CostMicro
	}
	pass := assistant+results > 0 && inTok+outTok > 0
	detail := fmt.Sprintf("assistant=%d tool_results=%d in=%d out=%d cost_micro=%d", assistant, results, inTok, outTok, cost)
	return CaseReport{
		Name: c.Name, Kind: "live-agent", Pass: pass, Detail: detail,
		Metrics: map[string]any{
			"assistant_msgs": assistant, "tool_results": results,
			"in_tok": inTok, "out_tok": outTok, "cost_micro": cost,
		},
	}
}

// RequireLive skips the caller unless nightly env config is present.
func RequireLive(t interface {
	Helper()
	Skip(...any)
}) (LiveConfig, bool) {
	t.Helper()
	cfg, ok := LiveConfigFromEnv()
	if !ok {
		t.Skip("live nightly eval skipped: set NEKOMATA_EVAL_MODEL/BASE_URL/API_KEY")
		return LiveConfig{}, false
	}
	return cfg, true
}
