package ctxeng

import (
	"context"
	"sort"
	"strings"

	"nekomata/internal/domain"
	"nekomata/internal/provider"
	"nekomata/internal/store"
)

// Engine builds model requests and manages compaction (see Plan 05).
type Engine interface {
	BuildRequest(threadID string, items []domain.Item, caps provider.ModelCaps) (provider.ModelRequest, error)
	SetSkills(skills []SkillEntry)
	MaybeCompact(threadID string, usedTokens int) (bool, error)
	CompactNow(threadID, focus string) (domain.Item, error)
	Revert(compactionID string) error
}

type engine struct {
	st  store.Store
	cfg func() int
	compactOpts CompactOptions
	skills []SkillEntry
}

func New(st store.Store) Engine { return &engine{st: st} }

func (e *engine) BuildRequest(threadID string, items []domain.Item, caps provider.ModelCaps) (provider.ModelRequest, error) {
	var kept []domain.Item
	for _, it := range items {
		if domain.VisibleForModel(it) {
			kept = append(kept, it)
		}
	}
	kept = domain.SortForProjection(kept)
	var msgs []provider.WireMsg
	var sysParts []string
	for _, it := range kept {
		switch it.Kind {
		case domain.KindSystemReminder, domain.KindEnvironmentContext, domain.KindMemoryInjection, domain.KindCompaction, domain.KindHookInjection:
			if t, ok := it.Payload["text"].(string); ok && t != "" {
				sysParts = append(sysParts, domain.WrapFragment(it.Kind, 1, t))
			} else if s, ok := it.Payload["summary"].(string); ok && s != "" {
				sysParts = append(sysParts, domain.WrapFragment(it.Kind, 1, s))
			}
		case domain.KindUserMessage, domain.KindSteering:
			t, _ := it.Payload["text"].(string)
			msgs = append(msgs, provider.WireMsg{Role: "user", Text: domain.EscapeFragment(t)})
		case domain.KindAssistantMessage:
			t, _ := it.Payload["text"].(string)
			msgs = append(msgs, provider.WireMsg{Role: "assistant", Text: t})
		case domain.KindReasoning:
			t, _ := it.Payload["text"].(string)
			msgs = append(msgs, provider.WireMsg{Role: "assistant", Text: t})
		case domain.KindToolCall:
			name, _ := it.Payload["name"].(string)
			args, _ := it.Payload["args_json"].(string)
			callID, _ := it.Payload["call_id"].(string)
			msgs = append(msgs, provider.WireMsg{Role: "assistant", ToolCalls: []provider.ToolCallFrag{{CallID: callID, Name: name, ArgsJSON: args}}})
		case domain.KindToolResult:
			callID, _ := it.Payload["call_id"].(string)
			name, _ := it.Payload["name"].(string)
			text, _ := it.Payload["text"].(string)
			ok := true
			if v, exists := it.Payload["ok"]; exists {
				if b, isBool := v.(bool); isBool {
					ok = b
				}
			}
			msgs = append(msgs, provider.WireMsg{Role: "tool", ToolResult: &provider.ToolResultWire{CallID: callID, Name: name, OK: ok, Text: domain.EscapeFragment(text)}})
		}
	}
	msgs = mergeConsecutive(msgs)
	base := "You are Nekomata, a careful coding agent."
	parts := []string{domain.WrapFragment("base_system", 1, base)}
	if cat := renderSkillCatalog(e.skills); cat != "" { parts = append(parts, cat) }
	parts = append(parts, sysParts...)
	system := strings.Join(parts, "\n\n")
	_ = sort.StringSlice{}
	_ = caps
	return provider.ModelRequest{System: system, Messages: msgs, Meta: map[string]any{}}, nil
}

func mergeConsecutive(msgs []provider.WireMsg) []provider.WireMsg {
	var out []provider.WireMsg
	for _, m := range msgs {
		if len(out) == 0 {
			out = append(out, m)
			continue
		}
		last := &out[len(out)-1]
		if last.Role == m.Role && len(last.ToolCalls) == 0 && len(m.ToolCalls) == 0 && last.ToolResult == nil && m.ToolResult == nil && m.Text != "" {
			last.Text = last.Text + "\n\n" + m.Text
			continue
		}
		out = append(out, m)
	}
	return out
}



func (e *engine) Revert(compactionID string) error {
	_, err := e.st.RevertCompaction(context.Background(), compactionID)
	return err
}

// EstimateTokens s = ceil(runes/4).
func EstimateTokens(s string) int {
	n := len([]rune(s))
	return (n + 3) / 4
}
