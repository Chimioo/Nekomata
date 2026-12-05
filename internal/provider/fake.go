package provider

import "context"

// FakeProvider is a scripted provider for tests (see Plan 17 testkit).
// ToolCalls are emitted on the first Stream call only unless AlwaysToolCalls
// is set, which models a multi-step script without looping forever.
type FakeProvider struct {
	Text            string
	Reasoning       string
	ToolCalls       []ToolCallFrag
	Usage           *Usage
	Err             *ProviderErr
	LatencyMs       int64
	AlwaysToolCalls bool
	LastReq         ModelRequest
	calls           int
}

func (f *FakeProvider) Stream(ctx context.Context, req ModelRequest) (<-chan StreamEvent, error) {
	ch := make(chan StreamEvent, 16)
	f.calls++
	f.LastReq = req
	first := f.calls == 1
	go func() {
		defer close(ch)
		if f.Err != nil {
			ch <- StreamEvent{Kind: "error", Err: f.Err}
			return
		}
		if f.Reasoning != "" {
			ch <- StreamEvent{Kind: "reasoning_delta", Reasoning: f.Reasoning}
		}
		if f.Text != "" {
			ch <- StreamEvent{Kind: "text_delta", Text: f.Text}
		}
		if first || f.AlwaysToolCalls {
			for _, tc := range f.ToolCalls {
				tc := tc
				ch <- StreamEvent{Kind: "tool_call_done", CallID: tc.CallID, ToolCall: &tc}
			}
		}
		if f.Usage != nil {
			ch <- StreamEvent{Kind: "usage", Usage: f.Usage}
		} else {
			ch <- StreamEvent{Kind: "usage", Usage: &Usage{InTok: 10, OutTok: 5}}
		}
		ch <- StreamEvent{Kind: "done"}
	}()
	return ch, nil
}

func (f *FakeProvider) Capabilities(model string) ModelCaps {
	return ModelCaps{Context: 128000, MaxOutput: 4096, Vision: false, ToolUse: true, Reasoning: false, Cache: false}
}

func (f *FakeProvider) Family() string { return "fake" }

// FakeHub always returns the same fake.
type FakeHub struct {
	P Provider
}

func (h *FakeHub) Get(providerID, model string) (Provider, error) { return h.P, nil }
func (h *FakeHub) List() []Info                                   { return []Info{{ID: "fake", Models: []string{"fake-1"}}} }
