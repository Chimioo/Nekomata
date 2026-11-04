package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/errx"
	"nekomata/internal/hook"
	"nekomata/internal/obs"
	"nekomata/internal/perm"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

// ApprovalBroker asks a UI to approve one tool call (Plan 06 §3, 13 §4).
// Implementations must honour ctx cancellation and return false on deny/expiry.
type ApprovalBroker interface {
	RequestApproval(ctx context.Context, threadID, toolName string, req map[string]any) (bool, error)
}

// MemoryProvider injects relevant memory text at the start of a Turn (Plan 12 §4).
type MemoryProvider interface {
	Inject(ctx context.Context, projectID, threadID, query string) (text string, ids []string, err error)
}

// Runtime is the per-thread agent loop (Plan 06).
// One Runtime owns many threads; per-thread start turns are serialized.
type Runtime struct {
	st    store.Store
	eng   ctxeng.Engine
	hub   provider.Hub
	tools tool.Registry

	PermMode  string
	PermRules []perm.Rule
	Hooks     *hook.Engine
	Approver  ApprovalBroker
	Memory    MemoryProvider
	// Pricer converts usage to micro-USD (Plan 08 §5). Nil prices nothing
	// (all usage unpriced, cost 0).
	Pricer *provider.Pricer

	// EventSink receives NMP notifications (item/delta, turn/*, notification/*).
	EventSink func(threadID, method string, params map[string]any)

	Inspector *obs.Inspector

	MaxSteps         int
	MaxTokensPerTurn int
	ToolTimeout      time.Duration

	WorkspaceRoot string
	SandboxMode   string
	ExecutorID    string
	SkillRoots    []string

	threadMu sync.Map // threadID -> *sync.Mutex
	cancels  sync.Map // threadID -> context.CancelFunc
	steerMu  sync.Mutex
	pending  map[string][]string // threadID -> queued steer texts
}

func New(st store.Store, eng ctxeng.Engine, hub provider.Hub, tools tool.Registry) *Runtime {
	return &Runtime{
		st: st, eng: eng, hub: hub, tools: tools,
		PermMode: "auto", MaxSteps: 32, MaxTokensPerTurn: 128000,
		ToolTimeout:   60 * time.Second,
		WorkspaceRoot: ".", SandboxMode: "workspace-write", ExecutorID: "local",
		pending: map[string][]string{},
	}
}

// CompactNow forces an L2 compaction with operator focus (Plan 05 §5.5).
// It runs outside the turn loop so /compact stays responsive while a turn
// streams; callers hold no locks (the engine serializes store writes).
func (r *Runtime) CompactNow(threadID, focus string) (domain.Item, error) {
	return r.eng.CompactNow(threadID, focus)
}

// SetEventSink installs the NMP notification bridge (gateway writer).
func (r *Runtime) SetEventSink(fn func(threadID, method string, params map[string]any)) {
	r.EventSink = fn
}

func (r *Runtime) emit(threadID, method string, params map[string]any) {
	if r.EventSink != nil {
		r.EventSink(threadID, method, params)
	}
}

func (r *Runtime) lockFor(threadID string) *sync.Mutex {
	v, _ := r.threadMu.LoadOrStore(threadID, &sync.Mutex{})
	return v.(*sync.Mutex)
}

type StartOpts struct {
	ProviderID  string
	Model       string
	Profile     map[string]any
	ClientReqID string
	Attachments []map[string]any
	Overrides   map[string]any
	// TurnID allows callers to pre-allocate the ID for async dispatch.
	TurnID string
}

// StartTurn runs Preparing -> Streaming -> ToolPhase -> ... -> Finishing.
func (r *Runtime) StartTurn(ctx context.Context, threadID, text string, opts StartOpts) (string, error) {
	mu := r.lockFor(threadID)
	mu.Lock()
	defer mu.Unlock()

	th, err := r.st.GetThread(ctx, threadID)
	if err != nil {
		return "", err
	}
	turnID := opts.TurnID
	if turnID == "" {
		turnID = string(domain.NewID())
	}
	turnStart := time.Now().UTC().UnixMilli()
	if err := r.st.CreateTurn(ctx, store.Turn{ID: turnID, ThreadID: threadID, Status: "running", StartedAt: turnStart}); err != nil {
		return "", err
	}
	turnCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	r.cancels.Store(threadID, cancel)
	defer r.cancels.Delete(threadID)

	status := "failed"
	defer func() {
		ended := time.Now().UTC().UnixMilli()
		_ = r.st.UpdateTurn(context.Background(), turnID, func(t *store.Turn) error {
			if t.Status == "running" {
				t.Status = status
				t.EndedAt = &ended
			}
			return nil
		})
		if status == "completed" {
			r.emit(threadID, "turn/completed", map[string]any{"thread_id": threadID, "turn_id": turnID})
		} else {
			r.emit(threadID, "turn/failed", map[string]any{"thread_id": threadID, "turn_id": turnID, "reason": status})
		}
	}()
	r.emit(threadID, "turn/started", map[string]any{"thread_id": threadID, "turn_id": turnID})

	// user_prompt_submit runs before the message is persisted.
	effText := text
	if r.Hooks != nil {
		reps, updated, dec := r.Hooks.Run(turnCtx, "user_prompt_submit", map[string]any{"text": text, "thread_id": threadID})
		r.persistHookRuns(ctx, threadID, &turnID, "user_prompt_submit", reps)
		if v, ok := updated["text"].(string); ok && v != "" {
			effText = v
		}
		if dec.Decision == "deny" || dec.Decision == "block" {
			r.appendNotice(ctx, threadID, &turnID, "warn", "user prompt denied by hook: "+dec.Reason)
			status = "cancelled"
			return turnID, errx.New(errx.KindCancelled, "user prompt denied by hook")
		}
		if dec.AdditionalContext != "" {
			r.appendHookInjection(ctx, threadID, &turnID, "user_prompt_submit", dec.AdditionalContext)
		}
	}

	userItem := domain.Item{
		ID: string(domain.NewID()), ThreadID: threadID, TurnID: &turnID,
		Kind: domain.KindUserMessage, Origin: domain.OriginUser, ModelRole: domain.RoleUser,
		Vis: int(domain.VisModel | domain.VisUI | domain.VisSearch | domain.VisMemory), Status: "completed",
		Payload: map[string]any{"text": effText}, CreatedAt: turnStart,
	}
	if len(opts.Attachments) > 0 {
		userItem.Payload["attachments"] = opts.Attachments
	}
	savedUser, err := r.st.AppendItem(ctx, userItem)
	if err != nil {
		return turnID, err
	}
	r.emit(threadID, "item/completed", map[string]any{"thread": threadID, "item": savedUser})

	if r.isFirstTurn(ctx, threadID) || r.rebuildEnvironment(ctx, threadID) {
		r.appendEnvironment(ctx, threadID, &turnID)
	}
	if r.isFirstTurn(ctx, threadID) && r.Memory != nil {
		if injected, ids, err := r.Memory.Inject(turnCtx, th.ProjectID, threadID, effText); err == nil && injected != "" {
			item := domain.Item{
				ID: string(domain.NewID()), ThreadID: threadID, TurnID: &turnID,
				Kind: domain.KindMemoryInjection, Origin: domain.OriginMemory, ModelRole: domain.RoleUser,
				Vis: int(domain.VisModel | domain.VisUI), Status: "completed",
				Payload:   map[string]any{"text": injected, "memoryIds": ids},
				CreatedAt: time.Now().UTC().UnixMilli(),
			}
			if saved, err := r.st.AppendItem(ctx, item); err == nil {
				r.emit(threadID, "item/completed", map[string]any{"thread": threadID, "item": saved})
			}
		}
	}

	p, err := r.hub.Get(opts.ProviderID, opts.Model)
	if err != nil {
		return turnID, err
	}
	caps := p.Capabilities(opts.Model)

	totalTokens := 0
	var allUsage provider.Usage
	var allCostMicro int64
	steps := 0
	warnedToolBudget := false
	expanded := map[string]bool{}
	for {
		if turnCtx.Err() != nil {
			status = "cancelled"
			r.appendNotice(ctx, threadID, &turnID, "info", "turn interrupted")
			return turnID, nil
		}
		steps++
		if steps > r.MaxSteps {
			r.appendNotice(ctx, threadID, &turnID, "warn", "max_steps reached; stopping")
			break
		}
		r.flushSteers(ctx, threadID, &turnID)
		// Plan 05 §5.1 window priority: ModelCaps > pricing.toml > Config.
		window := provider.ResolveWindow(caps, r.Pricer, opts.Model, opts.ProviderID, 0)
		compacted, _ := r.eng.MaybeCompactWithWindow(threadID, 0, window)
		if compacted && r.Memory != nil {
			if query := r.lastUserText(ctx, threadID); query != "" {
				if injected, ids, err := r.Memory.Inject(turnCtx, th.ProjectID, threadID, query); err == nil && injected != "" {
					item := domain.Item{
						ID: string(domain.NewID()), ThreadID: threadID, TurnID: &turnID,
						Kind: domain.KindMemoryInjection, Origin: domain.OriginMemory, ModelRole: domain.RoleUser,
						Vis: int(domain.VisModel | domain.VisUI), Status: "completed",
						Payload:   map[string]any{"text": injected, "memoryIds": ids},
						CreatedAt: time.Now().UTC().UnixMilli(),
					}
					if saved, err := r.st.AppendItem(ctx, item); err == nil {
						r.emit(threadID, "item/completed", map[string]any{"thread": threadID, "item": saved})
					}
				}
			}
		}

		items, err := r.st.ListItems(ctx, threadID, 0, 4000)
		if err != nil {
			return turnID, err
		}
		req, err := r.eng.BuildRequest(threadID, items, ctxeng.BuildOpts{
			Caps: caps, ProviderFamily: p.Family(), CacheTailN: 2,
		})
		if err != nil {
			return turnID, err
		}
		if r.tools != nil {
			wire, staged := buildModelTools(r.tools.List(), expanded)
			req.Tools = append(req.Tools, wire...)
			toolTokens := 0
			for _, t := range r.tools.List() {
				toolTokens += ctxeng.EstimateTokens(t.Name + t.Description + t.SchemaJSON)
			}
			if staged && !warnedToolBudget {
				warnedToolBudget = true
				r.appendNotice(ctx, threadID, &turnID, "info", "tool catalog exceeds 12k tokens; staged: name+description only, use tool_search/tool_expand for schemas")
			} else if toolTokens > 12000 && !warnedToolBudget {
				warnedToolBudget = true
				r.appendNotice(ctx, threadID, &turnID, "info", "tool catalog exceeds 12k tokens; consider narrowing MCP tool allowlists")
			}
		}
		if r.Hooks != nil {
			reps, _, dec := r.Hooks.Run(turnCtx, "pre_model_request", map[string]any{"system": req.System, "messages": len(req.Messages), "thread_id": threadID})
			r.persistHookRuns(ctx, threadID, &turnID, "pre_model_request", reps)
			if dec.AdditionalContext != "" {
				r.appendHookInjection(ctx, threadID, &turnID, "pre_model_request", dec.AdditionalContext)
			}
			if dec.Decision == "deny" || dec.Decision == "block" {
				r.appendNotice(ctx, threadID, &turnID, "warn", "model request denied by hook")
				break
			}
		}

		res, err := r.streamTurn(turnCtx, threadID, &turnID, p, opts.Model, req)
		if r.Inspector != nil {
			reqJSON, _ := json.Marshal(req)
			sum := sha256.Sum256(reqJSON)
			snap := obs.RequestSnapshot{
				ThreadID: threadID, TurnID: turnID, Provider: opts.ProviderID, Model: opts.Model,
				ReqHash: hex.EncodeToString(sum[:]), RedactedReq: string(reqJSON),
				LatencyMs: res.latencyMs,
			}
			if res.usage != nil {
				snap.Usage = map[string]any{"in_tok": res.usage.InTok, "out_tok": res.usage.OutTok,
					"cache_read": res.usage.CacheRead, "reasoning_tok": res.usage.ReasoningTok}
			}
			if len(res.text) > 2048 {
				snap.RespHead = res.text[:2048]
			} else {
				snap.RespHead = res.text
			}
			r.Inspector.Add(snap)
		}
		if err != nil {
			if errors.Is(turnCtx.Err(), context.Canceled) {
				status = "cancelled"
				return turnID, nil
			}
			r.appendNotice(ctx, threadID, &turnID, "error", "provider error: "+err.Error())
			return turnID, err
		}
		if res.usage != nil {
			allUsage.InTok += res.usage.InTok
			allUsage.OutTok += res.usage.OutTok
			allUsage.CacheRead += res.usage.CacheRead
			allUsage.CacheWrite += res.usage.CacheWrite
			allUsage.ReasoningTok += res.usage.ReasoningTok
			costMicro, _ := r.Pricer.Cost(opts.Model, opts.ProviderID, *res.usage)
			allCostMicro += costMicro
			_ = r.st.AddUsage(ctx, store.UsageRow{
				ThreadID: threadID, TurnID: &turnID, Provider: opts.ProviderID, Model: opts.Model,
				InTok: res.usage.InTok, OutTok: res.usage.OutTok, CacheRead: res.usage.CacheRead,
				CacheWrite: res.usage.CacheWrite, ReasoningTok: res.usage.ReasoningTok,
				LatencyMs: res.latencyMs, CostMicro: costMicro,
			})
			totalTokens += int(res.usage.InTok + res.usage.OutTok)
		} else {
			totalTokens += ctxeng.EstimateTokens(req.System)
			for _, m := range req.Messages {
				totalTokens += ctxeng.EstimateTokens(m.Text)
			}
			totalTokens += ctxeng.EstimateTokens(res.text)
		}
		if r.MaxTokensPerTurn > 0 && totalTokens > r.MaxTokensPerTurn {
			r.appendNotice(ctx, threadID, &turnID, "warn", "max_tokens_per_turn exceeded; stopping")
			break
		}

		if len(res.toolCalls) == 0 {
			if r.Hooks != nil {
				reps, _, dec := r.Hooks.Run(turnCtx, "turn_stop", map[string]any{"text": res.text, "thread_id": threadID})
				r.persistHookRuns(ctx, threadID, &turnID, "turn_stop", reps)
				if dec.Decision == "block" || dec.Decision == "continue" {
					r.appendHookInjection(ctx, threadID, &turnID, "turn_stop", dec.Reason)
					continue
				}
			}
			break
		}
		if err := r.runToolCalls(turnCtx, threadID, &turnID, res.toolCalls, expanded); err != nil {
			if errors.Is(turnCtx.Err(), context.Canceled) {
				status = "cancelled"
				return turnID, nil
			}
			return turnID, err
		}
	}

	// Finishing: usage + stats + events.
	stats := domain.Item{
		ID: string(domain.NewID()), ThreadID: threadID, TurnID: &turnID,
		Kind: domain.KindTurnStats, Origin: domain.OriginSystem, ModelRole: domain.RoleNone,
		Vis: int(domain.VisUI), Status: "completed",
		Payload: map[string]any{
			"tokens": map[string]any{
				"in": allUsage.InTok, "out": allUsage.OutTok,
				"cacheRead": allUsage.CacheRead, "reasoning": allUsage.ReasoningTok,
			},
			"costMicro": allCostMicro, "latencyMs": time.Now().UTC().UnixMilli() - turnStart, "steps": steps,
		},
		CreatedAt: time.Now().UTC().UnixMilli(),
	}
	if _, err := r.st.AppendItem(ctx, stats); err != nil {
		return turnID, err
	}
	r.emit(threadID, "item/completed", map[string]any{"thread": threadID, "item": stats})
	status = "completed"
	return turnID, nil
}

type streamResult struct {
	text      string
	reasoning string
	toolCalls []provider.ToolCallFrag
	usage     *provider.Usage
	latencyMs int64
}

// streamTurn consumes one model stream, persists completed items and emits deltas.
// Retries rate_limited/network/server_5xx up to 3 times (Plan 06 §6/08 §4).
func (r *Runtime) streamTurn(ctx context.Context, threadID string, turnID *string, p provider.Provider, model string, req provider.ModelRequest) (streamResult, error) {
	var out streamResult
	attempts := 0
	for {
		attempts++
		start := time.Now()
		ch, err := p.Stream(ctx, req)
		if err != nil {
			if attempts < 3 && retryableProviderErr(err) {
				if !sleepCtx(ctx, provider.Backoff(attempts)) {
					return out, ctx.Err()
				}
				continue
			}
			return out, err
		}
		assistantID := string(domain.NewID())
		var text, reasoning string
		var calls []provider.ToolCallFrag
		var usage *provider.Usage
		var perr *provider.ProviderErr
		seq := int64(0)
		for ev := range ch {
			switch ev.Kind {
			case "text_delta":
				text += ev.Text
				seq++
				r.emit(threadID, "item/delta", map[string]any{
					"thread_id": threadID, "item_id": assistantID, "kind": "assistant_message",
					"delta": ev.Text, "total_bytes": len(text),
				})
			case "reasoning_delta":
				reasoning += ev.Reasoning
				r.emit(threadID, "item/delta", map[string]any{
					"thread_id": threadID, "item_id": assistantID + "-r", "kind": "reasoning",
					"delta": ev.Reasoning, "total_bytes": len(reasoning),
				})
			case "tool_call_done":
				if ev.ToolCall != nil {
					calls = append(calls, *ev.ToolCall)
				}
			case "usage":
				usage = ev.Usage
			case "error":
				perr = ev.Err
			}
		}
		if perr != nil {
			if attempts < 3 && (perr.Kind == "rate_limited" || perr.Kind == "network" || perr.Kind == "server_5xx") {
				wait := provider.Backoff(attempts)
				if perr.RetryAfterMs != nil {
					wait = time.Duration(*perr.RetryAfterMs) * time.Millisecond
				}
				if !sleepCtx(ctx, wait) {
					return out, ctx.Err()
				}
				continue
			}
			if perr.Kind == "context_overflow" && attempts < 2 {
				_, _ = r.eng.MaybeCompact(threadID, 1<<30)
				continue
			}
			return out, perr
		}
		out = streamResult{text: text, reasoning: reasoning, toolCalls: calls, usage: usage, latencyMs: time.Since(start).Milliseconds()}

		now := time.Now().UTC().UnixMilli()
		if reasoning != "" {
			rit := domain.Item{
				ID: string(domain.NewID()), ThreadID: threadID, TurnID: turnID,
				Kind: domain.KindReasoning, Origin: domain.OriginModel, ModelRole: domain.RoleAssistant,
				Vis: int(domain.VisModel | domain.VisUI), Status: "completed",
				Payload:      map[string]any{"text": reasoning, "provider": p.Family()},
				ProviderData: map[string]any{"provider": p.Family()},
				CreatedAt:    now,
			}
			if saved, err := r.st.AppendItem(ctx, rit); err == nil {
				r.emit(threadID, "item/completed", map[string]any{"thread": threadID, "item": saved})
			}
		}
		if text != "" {
			it := domain.Item{
				ID: assistantID, ThreadID: threadID, TurnID: turnID,
				Kind: domain.KindAssistantMessage, Origin: domain.OriginModel, ModelRole: domain.RoleAssistant,
				Vis: int(domain.VisModel | domain.VisUI | domain.VisSearch), Status: "completed",
				Payload: map[string]any{"text": text}, CreatedAt: now,
			}
			saved, err := r.st.AppendItem(ctx, it)
			if err != nil {
				return out, err
			}
			r.emit(threadID, "item/completed", map[string]any{"thread": threadID, "item": saved})
		}
		for _, tc := range calls {
			it := domain.Item{
				ID: string(domain.NewID()), ThreadID: threadID, TurnID: turnID,
				Kind: domain.KindToolCall, Origin: domain.OriginModel, ModelRole: domain.RoleAssistant,
				Vis: int(domain.VisModel | domain.VisUI), Status: "completed",
				Payload:   map[string]any{"name": tc.Name, "args_json": tc.ArgsJSON, "call_id": tc.CallID},
				CreatedAt: now,
			}
			if saved, err := r.st.AppendItem(ctx, it); err == nil {
				r.emit(threadID, "item/completed", map[string]any{"thread": threadID, "item": saved})
			} else {
				return out, err
			}
		}
		return out, nil
	}
}

func retryableProviderErr(err error) bool {
	var pe *provider.ProviderErr
	if errors.As(err, &pe) {
		return pe.Kind == "rate_limited" || pe.Kind == "network" || pe.Kind == "server_5xx"
	}
	return false
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// runToolCalls executes the tool phase for one model response.
func (r *Runtime) runToolCalls(ctx context.Context, threadID string, turnID *string, calls []provider.ToolCallFrag, expanded map[string]bool) error {
	type callWork struct {
		call  provider.ToolCallFrag
		args  string
		spec  tool.Tool
		known bool
	}
	works := make([]callWork, 0, len(calls))
	for _, tc := range calls {
		spec, known := tool.Tool{}, false
		if r.tools != nil {
			spec, known = r.tools.Get(tc.Name)
		}
		works = append(works, callWork{call: tc, args: tc.ArgsJSON, spec: spec, known: known})
	}

	for i := range works {
		w := &works[i]
		// P2 staged meta tools are served locally without approval/hooks.
		if r.handleStagedMetaCall(ctx, threadID, turnID, w.call, expanded) {
			continue
		}
		// pre_tool_use (may rewrite input; the rewritten input is the only
		// input used by Decide and execution, Plan 06 §3).
		if r.Hooks != nil {
			reps, updated, dec := r.Hooks.Run(ctx, "pre_tool_use", map[string]any{
				"tool": w.call.Name, "args": w.args, "call_id": w.call.CallID, "thread_id": threadID,
			})
			r.persistHookRuns(ctx, threadID, turnID, "pre_tool_use", reps)
			if v, ok := updated["args"].(string); ok && v != "" {
				w.args = v
			}
			if v, ok := updated["input"].(string); ok && v != "" {
				w.args = v
			}
			if dec.Decision == "deny" {
				w.known = false
				_ = r.recordToolResult(ctx, threadID, turnID, w.call, false, "", "denied by hook: "+dec.Reason)
				continue
			}
		}
		dec := perm.Decide(w.call.Name, w.args, r.PermRules, r.PermMode)
		if w.known && w.spec.NeedsApproval && dec.Verdict == "allow" {
			dec = perm.Decision{Verdict: "ask", Reason: "tool requires approval", Risk: "med"}
		}
		if r.Hooks != nil {
			reps, _, hdec := r.Hooks.Run(ctx, "permission_request", map[string]any{
				"tool": w.call.Name, "args": w.args, "perm": dec.Verdict,
			})
			r.persistHookRuns(ctx, threadID, turnID, "permission_request", reps)
			if hdec.Decision == "deny" {
				dec = perm.Decision{Verdict: "deny", Reason: "hook denied", Risk: "high"}
			} else if hdec.Decision == "ask" && dec.Verdict == "allow" {
				dec = perm.Decision{Verdict: "ask", Reason: "hook asks", Risk: dec.Risk}
			}
			// Hook may only tighten (allow->ask/deny); never loosen perm deny.
		}
		if dec.Verdict == "deny" {
			_ = r.recordApprovalDecision(ctx, threadID, turnID, w.call.Name, "denied", "policy")
			_ = r.recordToolResult(ctx, threadID, turnID, w.call, false, "", "denied: "+dec.Reason)
			continue
		}
		if dec.Verdict == "ask" {
			approved := false
			if r.Approver != nil {
				var err error
				approved, err = r.Approver.RequestApproval(ctx, threadID, w.call.Name, map[string]any{
					"args": redactArgs(w.args), "risk": dec.Risk, "summary": summarizeCall(w.call.Name, w.args),
				})
				if err != nil && !errors.Is(err, context.Canceled) {
					approved = false
				}
			}
			decision := "denied"
			if approved {
				decision = "approved"
			}
			_ = r.recordApprovalDecision(ctx, threadID, turnID, w.call.Name, decision, "approval")
			if !approved {
				_ = r.recordToolResult(ctx, threadID, turnID, w.call, false, "", "denied: approval not granted")
				continue
			}
		}
		if !w.known || r.tools == nil {
			_ = r.recordToolResult(ctx, threadID, turnID, w.call, false, "", "unknown tool: "+w.call.Name)
			continue
		}
		timeout := r.ToolTimeout
		if t, ok := argTimeout(w.args); ok && t > 0 {
			timeout = t
		}
		callCtx, cancel := context.WithTimeout(ctx, timeout)
		t0 := time.Now()
		res, err := r.tools.Invoke(callCtx, tool.Call{Name: w.call.Name, ArgsJSON: w.args, CallID: w.call.CallID})
		cancel()
		lat := time.Since(t0).Milliseconds()
		ok, text, errText := res.OK, res.Text, res.Error
		if err != nil {
			ok, errText = false, err.Error()
			if errors.Is(err, context.DeadlineExceeded) {
				errText = "timeout"
			}
		}
		if r.Hooks != nil && ok {
			reps, _, dec := r.Hooks.Run(ctx, "post_tool_use", map[string]any{
				"tool": w.call.Name, "text": text, "ok": true, "latency_ms": lat,
			})
			r.persistHookRuns(ctx, threadID, turnID, "post_tool_use", reps)
			if dec.AdditionalContext != "" {
				r.appendHookInjection(ctx, threadID, turnID, "post_tool_use", dec.AdditionalContext)
			}
			if dec.SuppressOutput {
				text = "[output suppressed by hook]"
			}
		} else if r.Hooks != nil {
			reps, _, dec := r.Hooks.Run(ctx, "post_tool_failure", map[string]any{
				"tool": w.call.Name, "error": errText, "latency_ms": lat,
			})
			r.persistHookRuns(ctx, threadID, turnID, "post_tool_failure", reps)
			if dec.AdditionalContext != "" {
				r.appendHookInjection(ctx, threadID, turnID, "post_tool_failure", dec.AdditionalContext)
			}
		}
		_ = r.recordToolResultLat(ctx, threadID, turnID, w.call, ok, text, errText, lat)
		if ok && w.call.Name == "read" {
			r.maybeSkillUsed(ctx, threadID, turnID, w.args)
		}
	}
	return nil
}

// maybeSkillUsed records skill_used when a read resolves inside a skill root
// (Plan 10 §5).
func (r *Runtime) maybeSkillUsed(ctx context.Context, threadID string, turnID *string, argsJSON string) {
	if len(r.SkillRoots) == 0 {
		return
	}
	var a map[string]any
	if json.Unmarshal([]byte(argsJSON), &a) != nil {
		return
	}
	p, _ := a["path"].(string)
	if p == "" {
		return
	}
	abs := p
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(r.WorkspaceRoot, p)
	}
	abs, _ = filepath.Abs(abs)
	for _, root := range r.SkillRoots {
		rabs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(rabs, abs)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		parts := strings.Split(rel, string(filepath.Separator))
		skillName := ""
		if len(parts) > 0 {
			skillName = parts[0]
		}
		it := domain.Item{
			ID: string(domain.NewID()), ThreadID: threadID, TurnID: turnID,
			Kind: domain.KindSkillUsed, Origin: domain.OriginSkill, ModelRole: domain.RoleNone,
			Vis: int(domain.VisUI), Status: "completed",
			Payload:   map[string]any{"skill": skillName, "path": abs},
			CreatedAt: time.Now().UTC().UnixMilli(),
		}
		if saved, err := r.st.AppendItem(ctx, it); err == nil {
			r.emit(threadID, "item/completed", map[string]any{"thread": threadID, "item": saved})
		}
		return
	}
}

func (r *Runtime) recordToolResult(ctx context.Context, threadID string, turnID *string, tc provider.ToolCallFrag, ok bool, text, errText string) error {
	return r.recordToolResultLat(ctx, threadID, turnID, tc, ok, text, errText, 0)
}

func (r *Runtime) recordToolResultLat(ctx context.Context, threadID string, turnID *string, tc provider.ToolCallFrag, ok bool, text, errText string, latency int64) error {
	payload := map[string]any{
		"call_id": tc.CallID, "name": tc.Name, "ok": ok, "text": text, "latency_ms": latency,
	}
	if errText != "" {
		payload["error"] = errText
		if text == "" {
			// domain requires text; empty text is allowed alongside error.
			payload["text"] = ""
		}
	}
	it := domain.Item{
		ID: string(domain.NewID()), ThreadID: threadID, TurnID: turnID,
		Kind: domain.KindToolResult, Origin: domain.OriginTool, ModelRole: domain.RoleTool,
		Vis: int(domain.VisModel | domain.VisUI), Status: "completed",
		Payload: payload, CreatedAt: time.Now().UTC().UnixMilli(),
	}
	saved, err := r.st.AppendItem(ctx, it)
	if err != nil {
		return err
	}
	r.emit(threadID, "item/completed", map[string]any{"thread": threadID, "item": saved})
	return nil
}

func (r *Runtime) recordApprovalDecision(ctx context.Context, threadID string, turnID *string, toolName, decision, by string) error {
	it := domain.Item{
		ID: string(domain.NewID()), ThreadID: threadID, TurnID: turnID,
		Kind: domain.KindApprovalRecord, Origin: domain.OriginSystem, ModelRole: domain.RoleNone,
		Vis: int(domain.VisUI), Status: "completed",
		Payload:   map[string]any{"approvalId": "", "tool": toolName, "decision": decision, "by": by},
		CreatedAt: time.Now().UTC().UnixMilli(),
	}
	saved, err := r.st.AppendItem(ctx, it)
	if err == nil {
		r.emit(threadID, "item/completed", map[string]any{"thread": threadID, "item": saved})
	}
	return err
}

func (r *Runtime) persistHookRuns(ctx context.Context, threadID string, turnID *string, event string, reps []hook.RunReport) {
	for _, rep := range reps {
		it := domain.Item{
			ID: string(domain.NewID()), ThreadID: threadID, TurnID: turnID,
			Kind: domain.KindHookRun, Origin: domain.OriginHook, ModelRole: domain.RoleNone,
			Vis: int(domain.VisUI), Status: "completed",
			Payload: map[string]any{
				"hook": rep.Hook, "event": event, "exitCode": rep.ExitCode,
				"latencyMs": rep.LatencyMs, "decision": rep.Decision.Decision,
			},
			CreatedAt: time.Now().UTC().UnixMilli(),
		}
		if saved, err := r.st.AppendItem(ctx, it); err == nil {
			r.emit(threadID, "item/completed", map[string]any{"thread": threadID, "item": saved})
		}
	}
}

func (r *Runtime) appendHookInjection(ctx context.Context, threadID string, turnID *string, event, text string) {
	if text == "" {
		return
	}
	it := domain.Item{
		ID: string(domain.NewID()), ThreadID: threadID, TurnID: turnID,
		Kind: domain.KindHookInjection, Origin: domain.OriginHook, ModelRole: domain.RoleUser,
		Vis: int(domain.VisModel | domain.VisUI), Status: "completed",
		Payload:   map[string]any{"hook": "hook", "event": event, "text": text},
		CreatedAt: time.Now().UTC().UnixMilli(),
	}
	if saved, err := r.st.AppendItem(ctx, it); err == nil {
		r.emit(threadID, "item/completed", map[string]any{"thread": threadID, "item": saved})
	}
}

func (r *Runtime) appendNotice(ctx context.Context, threadID string, turnID *string, level, text string) {
	it := domain.Item{
		ID: string(domain.NewID()), ThreadID: threadID, TurnID: turnID,
		Kind: domain.KindNotice, Origin: domain.OriginSystem, ModelRole: domain.RoleNone,
		Vis: int(domain.VisUI), Status: "completed",
		Payload:   map[string]any{"level": level, "text": text},
		CreatedAt: time.Now().UTC().UnixMilli(),
	}
	if saved, err := r.st.AppendItem(ctx, it); err == nil {
		r.emit(threadID, "item/completed", map[string]any{"thread": threadID, "item": saved})
		r.emit(threadID, "notification/message", map[string]any{"level": level, "text": text})
	}
}

func (r *Runtime) appendEnvironment(ctx context.Context, threadID string, turnID *string) {
	cwd := r.WorkspaceRoot
	if cwd == "" {
		cwd = "."
	}
	if abs, err := filepathAbs(cwd); err == nil {
		cwd = abs
	}
	it := domain.Item{
		ID: string(domain.NewID()), ThreadID: threadID, TurnID: turnID,
		Kind: domain.KindEnvironmentContext, Origin: domain.OriginSystem, ModelRole: domain.RoleUser,
		Vis: int(domain.VisModel), Status: "completed",
		Payload: map[string]any{
			"cwd": cwd, "os": runtime.GOOS, "shell": shellName(),
			"date": time.Now().UTC().Format(time.RFC3339), "sandbox": r.SandboxMode,
			"executor_id": r.ExecutorID,
		},
		CreatedAt: time.Now().UTC().UnixMilli(),
	}
	if saved, err := r.st.AppendItem(ctx, it); err == nil {
		r.emit(threadID, "item/completed", map[string]any{"thread": threadID, "item": saved})
	}
}

func (r *Runtime) lastUserText(ctx context.Context, threadID string) string {
	items, err := r.st.ListItems(ctx, threadID, 0, 4000)
	if err != nil {
		return ""
	}
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == domain.KindUserMessage || items[i].Kind == domain.KindSteering {
			if t, ok := items[i].Payload["text"].(string); ok {
				return t
			}
		}
	}
	return ""
}

func (r *Runtime) isFirstTurn(ctx context.Context, threadID string) bool {
	items, err := r.st.ListItems(ctx, threadID, 0, 4000)
	if err != nil {
		return false
	}
	turns := 0
	for _, it := range items {
		if it.Kind == domain.KindUserMessage {
			turns++
		}
	}
	return turns <= 1
}

// rebuildEnvironment reports whether the latest environment item was covered
// by a compaction (until_compaction lifetime).
func (r *Runtime) rebuildEnvironment(ctx context.Context, threadID string) bool {
	items, err := r.st.ListItems(ctx, threadID, 0, 4000)
	if err != nil {
		return false
	}
	lastCompaction := int64(-1)
	lastEnv := int64(-1)
	for _, it := range items {
		if it.Kind == domain.KindCompaction && it.SupersededBy == nil {
			lastCompaction = it.Seq
		}
		if it.Kind == domain.KindEnvironmentContext && it.SupersededBy == nil {
			lastEnv = it.Seq
		}
	}
	return lastEnv < 0 || lastEnv < lastCompaction
}

func (r *Runtime) flushSteers(ctx context.Context, threadID string, turnID *string) {
	r.steerMu.Lock()
	q := r.pending[threadID]
	if len(q) > 0 {
		r.pending[threadID] = nil
	}
	r.steerMu.Unlock()
	for _, text := range q {
		it := domain.Item{
			ID: string(domain.NewID()), ThreadID: threadID, TurnID: turnID,
			Kind: domain.KindSteering, Origin: domain.OriginUser, ModelRole: domain.RoleUser,
			Vis: int(domain.VisModel | domain.VisUI | domain.VisSearch | domain.VisMemory), Status: "completed",
			Payload:   map[string]any{"text": text},
			CreatedAt: time.Now().UTC().UnixMilli(),
		}
		if saved, err := r.st.AppendItem(ctx, it); err == nil {
			r.emit(threadID, "item/completed", map[string]any{"thread": threadID, "item": saved})
		}
	}
}

// Steer queues a message for the next step boundary (Plan 06 §3).
func (r *Runtime) Steer(ctx context.Context, threadID, text string) error {
	if _, err := r.st.GetThread(ctx, threadID); err != nil {
		return err
	}
	r.steerMu.Lock()
	r.pending[threadID] = append(r.pending[threadID], text)
	r.steerMu.Unlock()
	return nil
}

// Interrupt cancels the running turn (idempotent when idle).
func (r *Runtime) Interrupt(ctx context.Context, threadID string) error {
	if v, ok := r.cancels.Load(threadID); ok {
		if cancel, ok := v.(context.CancelFunc); ok {
			cancel()
		}
	}
	return nil
}

func summarizeCall(name, args string) string {
	s := name + " " + redactArgs(args)
	if len([]rune(s)) > 200 {
		return string([]rune(s)[:200])
	}
	return s
}

func redactArgs(args string) string {
	if len(args) > 4000 {
		return args[:4000] + "...[truncated]"
	}
	return args
}

func argTimeout(args string) (time.Duration, bool) {
	var m map[string]any
	if json.Unmarshal([]byte(args), &m) != nil {
		return 0, false
	}
	switch v := m["timeout"].(type) {
	case float64:
		return time.Duration(v * float64(time.Second)), true
	case int64:
		return time.Duration(v) * time.Second, true
	}
	return 0, false
}

func shellName() string {
	if runtime.GOOS == "windows" {
		return "powershell"
	}
	if s := os.Getenv("SHELL"); s != "" {
		return s
	}
	return "sh"
}

func filepathAbs(p string) (string, error) {
	if p == "" {
		return ".", nil
	}
	return filepath.Abs(p)
}
