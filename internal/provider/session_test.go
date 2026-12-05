package provider

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type captureDoer struct{ req *http.Request }

func (c *captureDoer) Do(req *http.Request) (*http.Response, error) {
	c.req = req
	return &http.Response{
		StatusCode: 200,
		Body:       io.NopCloser(strings.NewReader("data: [DONE]\n")),
		Header:     make(http.Header),
	}, nil
}

func drain(ch <-chan StreamEvent) {
	for range ch {
	}
}

type captureBodyDoer struct {
	req  *http.Request
	body string
}

func (c *captureBodyDoer) Do(req *http.Request) (*http.Response, error) {
	c.req = req
	raw, _ := io.ReadAll(req.Body)
	c.body = string(raw)
	return &http.Response{
		StatusCode: 400,
		Body:       io.NopCloser(strings.NewReader(`{"error":"stop"}`)),
		Header:     make(http.Header),
	}, nil
}

func TestRequestModelOverridesProviderDefault(t *testing.T) {
	// Chat: per-request model wins.
	{
		cap := &captureBodyDoer{}
		o := &OpenAIChat{BaseURL: "http://x", Model: "default", Doer: cap}
		ch, err := o.Stream(context.Background(), ModelRequest{Model: "want"})
		if err != nil {
			t.Fatal(err)
		}
		drain(ch)
		if !strings.Contains(cap.body, `"model":"want"`) {
			t.Fatalf("chat body must carry request model: %s", cap.body)
		}
	}
	// Responses: per-request model wins.
	{
		cap := &captureBodyDoer{}
		r := &OpenAIResponses{BaseURL: "http://x", Model: "default", Doer: cap}
		ch, err := r.Stream(context.Background(), ModelRequest{Model: "want"})
		if err != nil {
			t.Fatal(err)
		}
		drain(ch)
		if !strings.Contains(cap.body, `"model":"want"`) {
			t.Fatalf("responses body must carry request model: %s", cap.body)
		}
	}
	// Empty request model falls back to the provider default.
	cap := &captureBodyDoer{}
	o := &OpenAIChat{BaseURL: "http://x", Model: "default", Doer: cap}
	drain(mustStream(t, o))
	if !strings.Contains(cap.body, `"model":"default"`) {
		t.Fatalf("fallback body must carry provider model: %s", cap.body)
	}
}

func mustStream(t *testing.T, o *OpenAIChat) <-chan StreamEvent {
	t.Helper()
	ch, err := o.Stream(context.Background(), ModelRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func TestSessionHeaderFromMeta(t *testing.T) {
	// OpenAI chat: meta session becomes x-opencode-session.
	cap := &captureDoer{}
	o := &OpenAIChat{BaseURL: "http://x", Model: "m", Doer: cap}
	ch, err := o.Stream(context.Background(), ModelRequest{Meta: map[string]any{"session_id": "th-1"}})
	if err != nil {
		t.Fatal(err)
	}
	drain(ch)
	if cap.req == nil || cap.req.Header.Get("x-opencode-session") != "th-1" {
		t.Fatalf("chat session header missing: %+v", cap.req)
	}

	// Absent meta: no header.
	cap2 := &captureDoer{}
	o2 := &OpenAIChat{BaseURL: "http://x", Model: "m", Doer: cap2}
	ch2, err := o2.Stream(context.Background(), ModelRequest{})
	if err != nil {
		t.Fatal(err)
	}
	drain(ch2)
	if cap2.req.Header.Get("x-opencode-session") != "" {
		t.Fatalf("unexpected session header: %q", cap2.req.Header.Get("x-opencode-session"))
	}

	// Explicit config header wins (case-insensitive).
	cap3 := &captureDoer{}
	o3 := &OpenAIChat{
		BaseURL: "http://x", Model: "m", Doer: cap3,
		Headers: map[string]string{"X-Opencode-Session": "fixed"},
	}
	ch3, err := o3.Stream(context.Background(), ModelRequest{Meta: map[string]any{"session_id": "th-1"}})
	if err != nil {
		t.Fatal(err)
	}
	drain(ch3)
	if cap3.req.Header.Get("x-opencode-session") != "fixed" {
		t.Fatalf("explicit header must win: %q", cap3.req.Header.Get("x-opencode-session"))
	}

	// OpenAI responses: same behavior.
	cap4 := &captureDoer{}
	r := &OpenAIResponses{BaseURL: "http://x", Model: "m", Doer: cap4}
	ch4, err := r.Stream(context.Background(), ModelRequest{Meta: map[string]any{"session_id": "th-9"}})
	if err != nil {
		t.Fatal(err)
	}
	drain(ch4)
	if cap4.req.Header.Get("x-opencode-session") != "th-9" {
		t.Fatalf("responses session header missing: %+v", cap4.req)
	}
}
