package ctxeng

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"nekomata/internal/domain"
)

// Compaction options (Plan 05 S5). Zero values get defaults.
type CompactOptions struct {
	WindowTokens   int
	Threshold      float64
	ReserveOutput  int
	KeepTurns      int
	KeepFracMax    float64
	L1ArchiveBytes int
	// Timeout bounds one L2 attempt (Plan 05 §5.1 compaction_timeout).
	Timeout time.Duration
	// Summarizer produces the L2 summary; nil disables L2 (L1-only mode).
	Summarizer func(ctx context.Context, input string) (summary string, notes []string, err error)
	// SummarizerWithCandidates additionally returns memory candidates
	// (Plan 05 §5.4); takes precedence over Summarizer when set.
	SummarizerWithCandidates func(ctx context.Context, input string) (summary string, notes []string, candidates []MemoryCandidate, skills []string, err error)
	// CandidateSink persists candidates (memory write_mode rules live upstream).
	CandidateSink func(threadID string, candidates []MemoryCandidate)
}

// MemoryCandidate is one L2-proposed memory entry.
type MemoryCandidate struct {
	Scope   string `json:"scope"`
	Kind    string `json:"kind"`
	Content string `json:"content"`
}

func (o CompactOptions) withDefaults() CompactOptions {
	if o.WindowTokens <= 0 {
		o.WindowTokens = 128000
	}
	if o.Threshold <= 0 {
		o.Threshold = 0.8
	}
	if o.ReserveOutput <= 0 {
		o.ReserveOutput = 4096
	}
	if o.KeepTurns <= 0 {
		o.KeepTurns = 1
	}
	if o.KeepFracMax <= 0 {
		o.KeepFracMax = 0.2
	}
	if o.L1ArchiveBytes <= 0 {
		o.L1ArchiveBytes = 8192
	}
	if o.Timeout <= 0 {
		o.Timeout = 30 * time.Second
	}
	return o
}

// EngineOptions wires compaction config into the engine.
func (e *engine) SetCompactOptions(o CompactOptions) {
	e.compactOpts = o.withDefaults()
}

// MaybeCompact checks the trigger at a Turn/step boundary (Plan 05 S5.1).
// usedTokens==0 means estimate from stored items.
func (e *engine) MaybeCompact(threadID string, usedTokens int) (bool, error) {
	return e.MaybeCompactWithWindow(threadID, usedTokens, 0)
}

// MaybeCompactWithWindow applies a per-call window override (tokens) to the
// trigger check; non-positive windowTokens keeps the configured default.
// usedTokens is a candidate total from the last provider usage report; the
// trigger fires on max(usedTokens, estimateVisible) (Plan 05 §3 step 8).
func (e *engine) MaybeCompactWithWindow(threadID string, usedTokens int, windowTokens int64) (bool, error) {
	ctx := context.Background()
	opts := e.compactOpts.withDefaults()
	if windowTokens > 0 {
		opts.WindowTokens = int(windowTokens)
	}
	items, err := e.st.ListItems(ctx, threadID, 0, 2000)
	if err != nil {
		return false, err
	}
	est := estimateItems(visibleItems(items))
	e.cmpMu.Lock()
	e.calib[threadID] = est - usedTokens
	e.cmpMu.Unlock()
	used := usedTokens
	if est > used {
		used = est
	}
	limit := int(float64(opts.WindowTokens)*opts.Threshold) - opts.ReserveOutput
	if used < limit {
		return false, nil
	}
	if _, err := e.compact(threadID, "", opts); err != nil {
		return false, err
	}
	return true, nil
}

// CompactNow forces an L2 compaction with operator focus (Plan 05 S5.5 + /compact).
func (e *engine) CompactNow(threadID, focus string) (domain.Item, error) {
	return e.compact(threadID, focus, e.compactOpts.withDefaults())
}

// compact runs L1 always, then L2 when a summarizer is configured.
// L2 runs under CompactOptions.Timeout with exactly one retry (Plan 05
// §5.4); its failure never blocks the turn: the range stays visible so the
// next Preparing retries L2, and only after consecutive failures does an
// l1only item cover the range to guarantee progress (Plan 05 §5.1).
func (e *engine) compact(threadID, focus string, opts CompactOptions) (domain.Item, error) {
	ctx := context.Background()
	stored, err := e.st.ListItems(ctx, threadID, 0, 2000)
	if err != nil {
		return domain.Item{}, err
	}
	items := visibleItems(stored)
	// Never cut through a tool_call/tool_result pair: back the cut point
	// to the nearest turn boundary, keeping the last KeepTurns turns.
	cut := pickCutPoint(items, opts.KeepTurns)
	if cut < 0 {
		// Nothing compactable (empty thread or single in-flight turn).
		return domain.Item{}, fmt.Errorf("compact: nothing to cover")
	}
	from := items[0].Seq
	to := items[cut].Seq

	tokensBefore := estimateItems(items)
	// L1: archive oversized tool_result bodies + trim old reasoning first;
	// their stubs supersede individually, history is never edited.
	if err := e.archiveLargeResults(ctx, threadID, items, opts.L1ArchiveBytes); err != nil {
		return domain.Item{}, err
	}
	e.trimOldReasoning(ctx, threadID, items)

	variant := "l1only"
	summary := ""
	var notes []string
	var candidates []MemoryCandidate
	var proposedSkills []string
	l2failed := false
	if focus != "__l1only__" && (opts.SummarizerWithCandidates != nil || opts.Summarizer != nil) {
		input := buildSummaryInput(items[:cut+1])
		if focus != "" {
			input = "Focus: " + focus + "\n\n" + input
		}
		summary, notes, candidates, proposedSkills, l2failed = e.runL2(ctx, input, opts)
		if !l2failed {
			variant = "full"
		}
	}
	if len(candidates) > 0 && opts.CandidateSink != nil && variant == "full" {
		opts.CandidateSink(threadID, candidates)
	}

	now := time.Now().UTC().UnixMilli()
	payload := map[string]any{
		"summary":       summary,
		"covers":        []int64{from, to},
		"anchor_seq":    to,
		"tokens_before": tokensBefore,
		"tokens_after":  estimateItems(visibleItems(mustList(e.st, threadID))),
		"model":         "compaction",
		"variant":       variant,
		"reverted":      false,
	}
	if len(notes) > 0 {
		payload["session_notes"] = notes
	}
	if len(candidates) > 0 && variant == "full" {
		payload["memory_candidate_count"] = len(candidates)
	}
	// Plan 10 §5: skill_used items in the covered range feed the L2
	// `skills_used` source (UI label + future summary input), merged with
	// LLM-proposed skills_used (Plan 05 §5.4), first-seen order.
	{
		merged := collectSkillsUsed(items[:cut+1])
		seen := map[string]bool{}
		for _, s := range merged {
			seen[s] = true
		}
		for _, s := range proposedSkills {
			if s == "" || seen[s] {
				continue
			}
			seen[s] = true
			merged = append(merged, s)
		}
		if len(merged) > 0 {
			payload["skills_used"] = merged
		}
	}
	anchor := to
	after := true
	it := domain.Item{
		ID: string(domain.NewID()), ThreadID: threadID,
		Kind: domain.KindCompaction, Origin: domain.OriginCompaction,
		ModelRole: domain.RoleUser,
		Vis:       int(domain.VisModel | domain.VisUI),
		Status:    "completed",
		AnchorSeq: &anchor, AnchorAfter: after,
		Payload: payload, CreatedAt: now,
	}
	if variant == "l1only" {
		if l2failed {
			payload["reason"] = "llm_failed_retry_pending"
			// The range stays visible so the next Preparing retries L2
			// (Plan 05 §5.1); only consecutive failures cover it to
			// guarantee progress.
			payload["superseded"] = false
			if e.noteL2Failure(threadID) >= 2 {
				payload["reason"] = "llm_failed"
				payload["superseded"] = true
			}
		} else {
			payload["reason"] = "llm_unconfigured"
			payload["superseded"] = true
		}
	}
	saved, err := e.st.AppendItem(ctx, it)
	if err != nil {
		return domain.Item{}, err
	}
	if v, _ := payload["superseded"].(bool); variant == "full" || v {
		if err := e.st.MarkSuperseded(ctx, threadID, from, to, saved.ID); err != nil {
			return domain.Item{}, err
		}
	}
	e.recordCompaction(threadID, saved.ID, variant)
	return saved, nil
}

// runL2 executes the L2 summarizer under timeout with exactly one retry
// (Plan 05 §5.4). It reports failure instead of degrading inline so the
// caller can keep the range visible for a next-Preparing retry.
func (e *engine) runL2(ctx context.Context, input string, opts CompactOptions) (summary string, notes []string, candidates []MemoryCandidate, skills []string, failed bool) {
	call := func() (string, []string, []MemoryCandidate, []string, error) {
		tctx, cancel := context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
		if opts.SummarizerWithCandidates != nil {
			return opts.SummarizerWithCandidates(tctx, input)
		}
		s, n, err := opts.Summarizer(tctx, input)
		return s, n, nil, nil, err
	}
	s, n, c, sk, err := call()
	if err == nil {
		return s, n, c, sk, false
	}
	// Exactly one retry, then degrade.
	s, n, c, sk, err = call()
	if err == nil {
		return s, n, c, sk, false
	}
	return "", nil, nil, nil, true
}

// visibleItems drops superseded history: estimates, cuts and L2 input all
// operate on what the model will actually see.
func visibleItems(items []domain.Item) []domain.Item {
	out := items[:0:0]
	for _, it := range items {
		if it.SupersededBy == nil {
			out = append(out, it)
		}
	}
	return out
}

// mustList refetches a thread's items for post-L1 estimates (best-effort).
func mustList(st interface {
	ListItems(ctx context.Context, threadID string, afterSeq int64, limit int) ([]domain.Item, error)
}, threadID string) []domain.Item {
	items, err := st.ListItems(context.Background(), threadID, 0, 4000)
	if err != nil {
		return nil
	}
	return visibleItems(items)
}

// trimOldReasoning archives reasoning older than the newest two (Plan 05
// §5.3: same-provider reasoning keeps the last 2; cross-provider is already
// stripped in projection). Each archived item gets an L1 stub that supersedes
// only that item.
func (e *engine) trimOldReasoning(ctx context.Context, threadID string, items []domain.Item) {
	var ids []int
	for i, it := range items {
		if it.Kind == domain.KindReasoning && it.SupersededBy == nil {
			ids = append(ids, i)
		}
	}
	if len(ids) <= 2 {
		return
	}
	for _, i := range ids[:len(ids)-2] {
		it := items[i]
		text, _ := it.Payload["text"].(string)
		sum := sha256.Sum256([]byte(text))
		key := hex.EncodeToString(sum[:])
		if err := e.st.UpsertBlob(ctx, key, int64(len(text)), "text/plain"); err != nil {
			continue
		}
		if err := e.st.BlobRef(ctx, key, 1); err != nil {
			continue
		}
		anchor := it.Seq
		stub := domain.Item{
			ID: string(domain.NewID()), ThreadID: threadID, TurnID: it.TurnID,
			Kind: domain.KindCompaction, Origin: domain.OriginCompaction, ModelRole: domain.RoleUser,
			Vis: int(domain.VisModel | domain.VisUI), Status: "completed",
			AnchorSeq: &anchor, AnchorAfter: true,
			Payload: map[string]any{
				"summary": "[reasoning trimmed: " + it.ID + ", blob:" + key + "]",
				"covers":  []int64{it.Seq, it.Seq}, "anchor_seq": it.Seq,
				"model": "l1", "template_ver": 1, "variant": "l1only", "reverted": false,
				"reason": "l1_reasoning_trim", "blob": key,
			},
			CreatedAt: time.Now().UTC().UnixMilli(),
		}
		saved, err := e.st.AppendItem(ctx, stub)
		if err != nil {
			continue
		}
		_ = e.st.MarkSuperseded(ctx, threadID, it.Seq, it.Seq, saved.ID)
	}
}

// archiveLargeResults writes oversized tool_result bodies to blobs and leaves
// an l1only compaction stub in the log (Plan 05 §5.3). History is never edited.
func (e *engine) archiveLargeResults(ctx context.Context, threadID string, items []domain.Item, limit int) error {
	for _, it := range items {
		if it.Kind != domain.KindToolResult || it.SupersededBy != nil {
			continue
		}
		text, _ := it.Payload["text"].(string)
		if len(text) <= limit {
			continue
		}
		sum := sha256.Sum256([]byte(text))
		key := hex.EncodeToString(sum[:])
		if err := e.st.UpsertBlob(ctx, key, int64(len(text)), "text/plain"); err != nil {
			return err
		}
		if err := e.st.BlobRef(ctx, key, 1); err != nil {
			return err
		}
		callID, _ := it.Payload["call_id"].(string)
		anchor := it.Seq
		stub := fmt.Sprintf("[tool result archived: call_id=%s, %d bytes, blob:%s]", callID, len(text), key)
		l1 := domain.Item{
			ID: string(domain.NewID()), ThreadID: threadID, TurnID: it.TurnID,
			Kind: domain.KindCompaction, Origin: domain.OriginCompaction, ModelRole: domain.RoleUser,
			Vis: int(domain.VisModel | domain.VisUI), Status: "completed",
			AnchorSeq: &anchor, AnchorAfter: true,
			Payload: map[string]any{
				"summary": stub, "covers": []int64{it.Seq, it.Seq}, "anchor_seq": it.Seq,
				"tokens_before": EstimateTokens(text), "tokens_after": EstimateTokens(stub),
				"model": "l1", "template_ver": 1, "variant": "l1only", "reverted": false,
				"reason": "l1_archive", "blob": key,
			},
			CreatedAt: time.Now().UTC().UnixMilli(),
		}
		saved, err := e.st.AppendItem(ctx, l1)
		if err != nil {
			return err
		}
		if err := e.st.MarkSuperseded(ctx, threadID, it.Seq, it.Seq, saved.ID); err != nil {
			return err
		}
	}
	return nil
}

// pickCutPoint returns the last index fully before the trailing keepTurns
// turn groups, keeping items with the same non-nil TurnID together.
func pickCutPoint(items []domain.Item, keepTurns int) int {
	if len(items) == 0 {
		return -1
	}
	if keepTurns <= 0 {
		keepTurns = 1
	}
	// Walk backward, counting distinct turn boundaries.
	seen := map[string]bool{}
	start := len(items)
	for i := len(items) - 1; i >= 0; i-- {
		tid := ""
		if items[i].TurnID != nil {
			tid = *items[i].TurnID
		} else {
			tid = "seq:" + fmt.Sprint(items[i].Seq)
		}
		if !seen[tid] {
			if len(seen) == keepTurns {
				break
			}
			seen[tid] = true
		}
		start = i
	}
	return start - 1
}

func estimateItems(items []domain.Item) int {
	total := 0
	for _, it := range items {
		if t, ok := it.Payload["text"].(string); ok {
			total += EstimateTokens(t)
		}
		if s, ok := it.Payload["summary"].(string); ok {
			total += EstimateTokens(s)
		}
	}
	return total
}

func buildSummaryInput(items []domain.Item) string {
	out := ""
	for _, it := range items {
		if t, ok := it.Payload["text"].(string); ok && t != "" {
			out += "[" + it.Kind + "] " + t + "\n"
		} else if s, ok := it.Payload["summary"].(string); ok && s != "" {
			out += "[compaction] " + s + "\n"
		}
		if len(out) > 60000 {
			break
		}
	}
	return out
}

// collectSkillsUsed aggregates distinct skill names from skill_used items in
// the covered range (Plan 10 §5). Order is first-seen for stable golden output.
func collectSkillsUsed(items []domain.Item) []string {
	var out []string
	seen := map[string]bool{}
	for _, it := range items {
		if it.Kind != domain.KindSkillUsed {
			continue
		}
		name, _ := it.Payload["skill"].(string)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}
