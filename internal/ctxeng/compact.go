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
	L1ArchiveBytes int
	// Summarizer produces the L2 summary; nil disables L2 (L1-only mode).
	Summarizer func(ctx context.Context, input string) (summary string, notes []string, err error)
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
	if o.L1ArchiveBytes <= 0 {
		o.L1ArchiveBytes = 8192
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
	ctx := context.Background()
	opts := e.compactOpts.withDefaults()
	if usedTokens <= 0 {
		items, err := e.st.ListItems(ctx, threadID, 0, 2000)
		if err != nil {
			return false, err
		}
		usedTokens = estimateItems(items)
	}
	limit := int(float64(opts.WindowTokens)*opts.Threshold) - opts.ReserveOutput
	if usedTokens < limit {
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
// L2 failure degrades to an L1-only item (never a bare supersede/physical delete).
func (e *engine) compact(threadID, focus string, opts CompactOptions) (domain.Item, error) {
	ctx := context.Background()
	items, err := e.st.ListItems(ctx, threadID, 0, 2000)
	if err != nil {
		return domain.Item{}, err
	}
	// Never cut through a tool_call/tool_result pair: back the cut point
	// to the nearest turn boundary (items sharing a TurnID stay together).
	cut := pickCutPoint(items)
	if cut < 0 {
		// Nothing compactable (empty thread or single in-flight turn).
		return domain.Item{}, fmt.Errorf("compact: nothing to cover")
	}
	from := items[0].Seq
	to := items[cut].Seq

	// L1: archive oversized tool_result bodies to blobs first.
	tokensBefore := estimateItems(items)
	if err := e.archiveLargeResults(ctx, threadID, items, opts.L1ArchiveBytes); err != nil {
		return domain.Item{}, err
	}

	variant := "l1only"
	summary := ""
	var notes []string
	if opts.Summarizer != nil && focus != "__l1only__" {
		input := buildSummaryInput(items[:cut+1])
		if focus != "" {
			input = "Focus: " + focus + "\n\n" + input
		}
		s, n, serr := opts.Summarizer(ctx, input)
		if serr != nil {
			// Degrade: L1-only item stays revertible + notice seed for the operator.
			summary = ""
			variant = "l1only"
			_ = notes
		} else {
			summary = s
			notes = n
			variant = "full"
		}
	}

	now := time.Now().UTC().UnixMilli()
	payload := map[string]any{
		"summary": summary,
		"covers":  []int64{from, to},
		"anchor_seq": to,
		"tokens_before": tokensBefore,
		"tokens_after":  estimateItems(items[cut+1:]),
		"model":   "compaction",
		"variant": variant,
		"reverted": false,
	}
	if len(notes) > 0 {
		payload["session_notes"] = notes
	}
	if variant == "l1only" {
		payload["reason"] = "llm_failed_or_unconfigured"
	}
	anchor := to
	after := true
	it := domain.Item{
		ID: string(domain.NewID()), ThreadID: threadID,
		Kind: domain.KindCompaction, Origin: domain.OriginCompaction,
		ModelRole: domain.RoleUser,
		Vis: int(domain.VisModel | domain.VisUI),
		Status: "completed",
		AnchorSeq: &anchor, AnchorAfter: after,
		Payload: payload, CreatedAt: now,
	}
	saved, err := e.st.AppendItem(ctx, it)
	if err != nil {
		return domain.Item{}, err
	}
	if err := e.st.MarkSuperseded(ctx, threadID, from, to, saved.ID); err != nil {
		return domain.Item{}, err
	}
	return saved, nil
}

// archiveLargeResults writes oversized tool_result bodies to blobs (L1, Plan 05 S5.3).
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
	}
	return nil
}

// pickCutPoint returns the last index fully before the trailing turn group,
// keeping items with the same non-nil TurnID together with the tail.
func pickCutPoint(items []domain.Item) int {
	if len(items) == 0 {
		return -1
	}
	// Identify the trailing turn group.
	tailTurn := items[len(items)-1].TurnID
	start := len(items) - 1
	if tailTurn != nil {
		for start > 0 && items[start-1].TurnID != nil && *items[start-1].TurnID == *tailTurn {
			start--
		}
	} else {
		start = len(items) - 1
	}
	cut := start - 1
	// Skip trailing notices/stats-only tails? Keep simple: cut must be >= 0.
	return cut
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
