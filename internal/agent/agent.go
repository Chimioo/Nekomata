package agent

import (
	"context"
	"sync"
	"time"

	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/errx"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
	"nekomata/internal/perm"
	"nekomata/internal/hook"
)

// Runtime is the minimal M0 agent loop (see Plan 06).
// M0 scope: single-turn text loop, one tool round, no hooks/MCP/memory.
type Runtime struct {
	st       store.Store
	eng      ctxeng.Engine
	hub      provider.Hub
	tools    tool.Registry
	PermMode string
	PermRules []perm.Rule
	Hooks *hook.Engine
	mu       sync.Mutex
	threadMu sync.Map // threadID -> *sync.Mutex
}

func New(st store.Store, eng ctxeng.Engine, hub provider.Hub, tools tool.Registry) *Runtime {
	return &Runtime{st: st, eng: eng, hub: hub, tools: tools, PermMode: "auto"}
}

func (r *Runtime) lockFor(threadID string) *sync.Mutex {
	v, _ := r.threadMu.LoadOrStore(threadID, &sync.Mutex{})
	return v.(*sync.Mutex)
}

type StartOpts struct {
	ProviderID string
	Model      string
	Profile    map[string]any
}

// StartTurn appends user_message then runs Preparing->Streaming->ToolPhase->Finishing.
func (r *Runtime) StartTurn(ctx context.Context, threadID, text string, opts StartOpts) (string, error) {
	mu := r.lockFor(threadID)
	mu.Lock()
	defer mu.Unlock()

	th, err := r.st.GetThread(ctx, threadID)
	if err != nil {
		return "", err
	}
	_ = th

	turnID := string(domain.NewID())
	turnStart := time.Now().UTC().UnixMilli()

	userItem := domain.Item{
		ID:        string(domain.NewID()),
		ThreadID:  threadID,
		TurnID:    &turnID,
		Kind:      domain.KindUserMessage,
		Origin:    domain.OriginUser,
		ModelRole: domain.RoleUser,
		Vis:       int(domain.VisModel | domain.VisUI | domain.VisSearch | domain.VisMemory),
		Status:    "completed",
		Payload:   map[string]any{"text": text},
		CreatedAt: turnStart,
	}
	if _, err := r.st.AppendItem(ctx, userItem); err != nil {
		return "", err
	}

	items, err := r.st.ListItems(ctx, threadID, 0, 2000)
	if err != nil {
		return "", err
	}

	p, err := r.hub.Get(opts.ProviderID, opts.Model)
	if err != nil {
		return "", err
	}
	caps := p.Capabilities(opts.Model)
	req, err := r.eng.BuildRequest(threadID, items, caps)
	if err != nil {
		return "", err
	}
	// provider tools
	var tdefs []provider.ToolDef
	if r.tools != nil {
		for _, t := range r.tools.List() {
			tdefs = append(tdefs, provider.ToolDef{Name: t.Name, Description: t.Description, SchemaJSON: t.SchemaJSON})
		}
	}
	req.Tools = tdefs

	ch, err := p.Stream(ctx, req)
	if err != nil {
		return "", err
	}
	var textBuf string
	var toolCalls []provider.ToolCallFrag
	var usage *provider.Usage
	for ev := range ch {
		switch ev.Kind {
		case "text_delta":
			textBuf += ev.Text
		case "tool_call_done":
			if ev.ToolCall != nil {
				toolCalls = append(toolCalls, *ev.ToolCall)
			}
		case "usage":
			usage = ev.Usage
		case "error":
			if ev.Err != nil {
				return turnID, errx.New(errx.KindProvider, ev.Err.Message)
			}
		}
	}

	if textBuf != "" {
		asst := domain.Item{
			ID: string(domain.NewID()), ThreadID: threadID, TurnID: &turnID,
			Kind: domain.KindAssistantMessage, Origin: domain.OriginModel, ModelRole: domain.RoleAssistant,
			Vis: int(domain.VisModel | domain.VisUI | domain.VisSearch), Status: "completed",
			Payload: map[string]any{"text": textBuf}, CreatedAt: time.Now().UTC().UnixMilli(),
		}
		if _, err := r.st.AppendItem(ctx, asst); err != nil {
			return turnID, err
		}
	}
	// one tool round (M0): execute sequentially, append tool_call + tool_result
	for _, tc := range toolCalls {
		callItem := domain.Item{
			ID: string(domain.NewID()), ThreadID: threadID, TurnID: &turnID,
			Kind: domain.KindToolCall, Origin: domain.OriginModel, ModelRole: domain.RoleAssistant,
			Vis: int(domain.VisModel | domain.VisUI), Status: "completed",
			Payload: map[string]any{"name": tc.Name, "args_json": tc.ArgsJSON, "call_id": tc.CallID},
			CreatedAt: time.Now().UTC().UnixMilli(),
		}
		if _, err := r.st.AppendItem(ctx, callItem); err != nil {
			return turnID, err
		}
		resText := "ok"
		ok := true
		errStr := ""
		effArgs := tc.ArgsJSON
		if r.Hooks != nil {
			reps, updated, _ := r.Hooks.Run(ctx, "pre_tool_use", map[string]any{"tool": tc.Name, "args": tc.ArgsJSON, "call_id": tc.CallID})
			if a, ok := updated[`args`].(string); ok && a != "" { effArgs = a }
			for _, rep := range reps {
				hr := domain.Item{ID: string(domain.NewID()), ThreadID: threadID, TurnID: &turnID,
				Kind: domain.KindHookRun, Origin: domain.OriginHook, ModelRole: domain.RoleNone,
				Vis: int(domain.VisUI), Status: "completed",
				Payload: map[string]any{"hook": rep.Hook, "event": "pre_tool_use", "exitCode": rep.ExitCode, "latencyMs": rep.LatencyMs, "decision": rep.Decision.Decision},
				CreatedAt: time.Now().UTC().UnixMilli(),}
				_, _ = r.st.AppendItem(ctx, hr)
			}
		}
		if r.tools != nil {
			t0 := time.Now()
		dec := perm.Decide(tc.Name, effArgs, r.PermRules, r.PermMode)
		if dec.Verdict == "deny" { ok = false; errStr = "denied: " + dec.Reason } else {
			res, ierr := r.tools.Invoke(ctx, tool.Call{Name: tc.Name, ArgsJSON: effArgs, CallID: tc.CallID})
			lat := time.Since(t0).Milliseconds()
			if ierr != nil {
				ok = false
				errStr = ierr.Error()
			} else {
				resText = res.Text
				ok = res.OK
				errStr = res.Error
				_ = lat
		}
			}
		}
		resItem := domain.Item{
			ID: string(domain.NewID()), ThreadID: threadID, TurnID: &turnID,
			Kind: domain.KindToolResult, Origin: domain.OriginTool, ModelRole: domain.RoleTool,
			Vis: int(domain.VisModel | domain.VisUI), Status: "completed",
			Payload: map[string]any{"call_id": tc.CallID, "name": tc.Name, "ok": ok, "text": resText, "error": errStr},
			CreatedAt: time.Now().UTC().UnixMilli(),
		}
		if _, err := r.st.AppendItem(ctx, resItem); err != nil {
			return turnID, err
		}
	}

	// turn stats (UI-only)
	inTok := 0
	outTok := 0
	if usage != nil {
		inTok = int(usage.InTok)
		outTok = int(usage.OutTok)
	} else {
		inTok = ctxeng.EstimateTokens(req.System)
		for _, m := range req.Messages {
			inTok += ctxeng.EstimateTokens(m.Text)
		}
		outTok = ctxeng.EstimateTokens(textBuf)
	}
	stats := domain.Item{
		ID: string(domain.NewID()), ThreadID: threadID, TurnID: &turnID,
		Kind: domain.KindTurnStats, Origin: domain.OriginSystem, ModelRole: domain.RoleNone,
		Vis: int(domain.VisUI), Status: "completed",
		Payload: map[string]any{
			"tokens": map[string]any{"in": inTok, "out": outTok, "cacheRead": 0, "reasoning": 0},
			"costMicro": 0, "latencyMs": time.Now().UTC().UnixMilli() - turnStart, "steps": 1,
		},
		CreatedAt: time.Now().UTC().UnixMilli(),
	}
	_, _ = r.st.AppendItem(ctx, stats)
	_, _ = r.eng.MaybeCompact(threadID, inTok+outTok)
	_ = turnStart
	return turnID, nil
}

func (r *Runtime) Interrupt(ctx context.Context, threadID string) error {
	return nil
}

func (r *Runtime) Steer(ctx context.Context, threadID, text string) error {
	steer := domain.Item{
		ID: string(domain.NewID()), ThreadID: threadID,
		Kind: domain.KindSteering, Origin: domain.OriginUser, ModelRole: domain.RoleUser,
		Vis: int(domain.VisModel | domain.VisUI | domain.VisSearch | domain.VisMemory), Status: "completed",
		Payload: map[string]any{"text": text},
		CreatedAt: time.Now().UTC().UnixMilli(),
	}
	_, err := r.st.AppendItem(ctx, steer)
	return err
}


