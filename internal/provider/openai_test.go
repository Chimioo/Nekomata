package provider

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type stubDoer struct {
	status int
	body   string
}

func (s stubDoer) Do(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: s.status,
		Body:       io.NopCloser(strings.NewReader(s.body)),
		Header:     make(http.Header),
	}, nil
}

func TestOpenAITextAndToolStream(t *testing.T) {
	sse := "data: {\"choices\":[{\"delta\":{\"content\":\"hel\"}}]}\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"lo\"}}]}\n" +
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"id\":\"c1\",\"function\":{\"name\":\"read\",\"arguments\":\"{\\\"path\\\":\\\"a\\\"}\"}}]}}]}\n" +
		"data: [DONE]\n"
	o := &OpenAIChat{BaseURL: "http://x", Model: "m", Doer: stubDoer{status: 200, body: sse}}
	ch, err := o.Stream(context.Background(), ModelRequest{System: "s", Messages: []WireMsg{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	text, tools, done := "", 0, false
	for ev := range ch {
		switch ev.Kind {
		case "text_delta":
			text += ev.Text
		case "tool_call_done":
			tools++
			if ev.ToolCall.ArgsJSON != "{\"path\":\"a\"}" {
				t.Fatalf("bad args: %s", ev.ToolCall.ArgsJSON)
			}
		case "done":
			done = true
		case "error":
			t.Fatal(ev.Err)
		}
	}
	if text != "hello" || tools != 1 || !done {
		t.Fatalf("text=%q tools=%d done=%v", text, tools, done)
	}
}

func TestOpenAIErrorKinds(t *testing.T) {
	for status, kind := range map[int]string{401: "auth", 429: "rate_limited", 500: "server_5xx"} {
		o := &OpenAIChat{BaseURL: "http://x", Model: "m", Doer: stubDoer{status: status, body: "nope"}}
		ch, _ := o.Stream(context.Background(), ModelRequest{})
		ev := <-ch
		if ev.Kind != "error" || ev.Err.Kind != kind {
			t.Fatalf("status %d -> %v", status, ev.Err)
		}
	}
}

func TestSystemAsUserCompat(t *testing.T) {
	o := &OpenAIChat{BaseURL: "http://x", Model: "m", Compat: Compat{SystemAsUser: true}}
	body := o.toChatRequest(ModelRequest{System: "sys", Messages: []WireMsg{{Role: "user", Text: "hi"}}})
	msgs := body["messages"].([]map[string]any)
	if msgs[0]["role"] != "user" {
		t.Fatal("system should downgrade to user")
	}
}
