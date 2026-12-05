package agent

import (
	"context"
	"errors"
	"strings"
	"time"

	"nekomata/internal/domain"
	"nekomata/internal/errx"
	"nekomata/internal/provider"
)

// Title generation is deliberately small and best-effort: one non-streaming
// model call after the first completed turn, no tools, no persisted items.
// Operators can also force a refresh through thread/autotitle.

const titleSystemPrompt = `You name conversations for a coding assistant.
Return ONLY the title:
- same language as the user's request;
- 2-6 words (or at most 24 Han characters);
- describe the task, not the assistant's answer;
- no quotes, labels, markdown, or trailing punctuation.`

const titleTimeout = 20 * time.Second

// isPlaceholderTitle reports titles that carry no operator intent, so the
// first successful turn may replace them. Custom/user titles are never
// overwritten unless a caller explicitly forces a regeneration.
func isPlaceholderTitle(title string) bool {
	switch strings.ToLower(strings.TrimSpace(title)) {
	case "", "untitled", "new thread", "new chat", "new conversation",
		"未命名", "未命名对话", "新聊天", "新会话", "新对话":
		return true
	}
	return false
}

// itemText returns the model-facing text payload of one item.
func itemText(it domain.Item) string {
	if it.Payload == nil {
		return ""
	}
	s, _ := it.Payload["text"].(string)
	return strings.TrimSpace(s)
}

// titleSource picks the first user request and the latest assistant reply.
func titleSource(items []domain.Item) (user, assistant string) {
	for _, it := range items {
		switch it.Kind {
		case domain.KindUserMessage:
			if user == "" {
				user = itemText(it)
			}
		case domain.KindAssistantMessage:
			if t := itemText(it); t != "" {
				assistant = t
			}
		}
	}
	return user, assistant
}

// GenerateTitle derives a short title and persists it. Auto calls (force
// false) only replace placeholder titles. It is safe to call concurrently:
// a later operator rename wins because the placeholder is re-checked before
// writing.
func (r *Runtime) GenerateTitle(ctx context.Context, threadID, providerID, model string, force bool) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if r == nil || r.st == nil {
		return "", errx.InvalidConfig("title generation unavailable")
	}
	th, err := r.st.GetThread(ctx, threadID)
	if err != nil {
		return "", err
	}
	if !force && !isPlaceholderTitle(th.Title) {
		return th.Title, nil
	}
	items, err := r.st.ListItems(ctx, threadID, 0, 200)
	if err != nil {
		return "", err
	}
	user, assistant := titleSource(items)
	if user == "" {
		return "", errx.InvalidConfig("thread has no user message yet")
	}

	title := ""
	if p, effModel, perr := r.titleProvider(providerID, model); perr == nil {
		// The built-in fake provider only proves wiring; its canned "configure
		// providers" text would make a terrible title. Use the local fallback.
		if p.Family() != "fake" {
			title, _ = streamTitle(ctx, p, effModel, user, assistant)
		}
	}
	title = cleanTitle(title)
	if title == "" {
		title = fallbackTitle(user)
	}
	if title == "" {
		return "", errx.InvalidConfig("could not derive a title")
	}

	if !force {
		// The operator may have renamed the thread while the model call ran.
		cur, err := r.st.GetThread(ctx, threadID)
		if err != nil {
			return "", err
		}
		if !isPlaceholderTitle(cur.Title) {
			return cur.Title, nil
		}
	}
	if err := r.st.UpdateThread(ctx, threadID, func(t *domain.Thread) error {
		t.Title = title
		return nil
	}); err != nil {
		return "", err
	}
	if upd, err := r.st.GetThread(ctx, threadID); err == nil {
		r.emit(threadID, "thread/updated", map[string]any{
			"thread_id": threadID,
			"title":     title,
			"thread":    toAPIThread(upd),
		})
	}
	return title, nil
}

// titleProvider resolves a provider for the one-shot title call. When the
// caller has no explicit selection, the first configured provider/model wins.
func (r *Runtime) titleProvider(providerID, model string) (provider.Provider, string, error) {
	if r.hub == nil {
		return nil, "", errx.InvalidConfig("no provider hub")
	}
	if providerID != "" {
		p, err := r.hub.Get(providerID, model)
		if err != nil {
			return nil, "", err
		}
		return p, model, nil
	}
	list := r.hub.List()
	if len(list) == 0 {
		return nil, "", errx.InvalidConfig("no provider configured")
	}
	providerID = list[0].ID
	if model == "" && len(list[0].Models) > 0 {
		model = list[0].Models[0]
	}
	p, err := r.hub.Get(providerID, model)
	if err != nil {
		return nil, "", err
	}
	return p, model, nil
}

// streamTitle performs the bounded title completion and returns raw text.
func streamTitle(ctx context.Context, p provider.Provider, model, user, assistant string) (string, error) {
	prompt := "User request:\n" + truncateRunes(user, 2000)
	if a := strings.TrimSpace(assistant); a != "" {
		prompt += "\n\nAssistant reply:\n" + truncateRunes(a, 1500)
	}
	tctx, cancel := context.WithTimeout(ctx, titleTimeout)
	defer cancel()
	ch, err := p.Stream(tctx, provider.ModelRequest{
		System:   titleSystemPrompt,
		Messages: []provider.WireMsg{{Role: "user", Text: prompt}},
		Model:    model,
	})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for ev := range ch {
		switch ev.Kind {
		case "text_delta":
			b.WriteString(ev.Text)
		case "error":
			if ev.Err != nil {
				return b.String(), errors.New(ev.Err.Error())
			}
		}
	}
	return b.String(), nil
}

// cleanTitle keeps the first line, strips common labels/quotes/punctuation and
// bounds the result so a chatty model cannot flood the sidebar.
func cleanTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	lower := strings.ToLower(s)
	for _, prefix := range []string{
		"thread title:", "conversation title:", "title:", "title：",
		"会话标题:", "会话标题：", "标题:", "标题：",
	} {
		if strings.HasPrefix(lower, prefix) {
			s = strings.TrimSpace(s[len(prefix):])
			break
		}
	}
	s = strings.Trim(s, "\"'`“”‘’「」『』《》*_ ")
	s = strings.TrimSpace(s)
	s = strings.TrimRight(s, "。.!！?？,，;；:：")
	s = strings.Join(strings.Fields(s), " ")
	return truncateRunes(s, 48)
}

// fallbackTitle derives a readable title from the first user line when the
// provider is unavailable or returns nothing.
func fallbackTitle(user string) string {
	s := strings.TrimSpace(user)
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimLeft(line, "#>-* ")
		if line != "" {
			s = line
			break
		}
	}
	s = strings.Join(strings.Fields(s), " ")
	return truncateRunes(s, 40)
}

func truncateRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n])
}

// claimTitle prevents duplicate in-flight generations for one thread.
func (r *Runtime) claimTitle(threadID string) bool {
	r.titleMu.Lock()
	defer r.titleMu.Unlock()
	if r.titlePending == nil {
		r.titlePending = map[string]bool{}
	}
	if r.titlePending[threadID] {
		return false
	}
	r.titlePending[threadID] = true
	return true
}

func (r *Runtime) releaseTitle(threadID string) {
	r.titleMu.Lock()
	delete(r.titlePending, threadID)
	r.titleMu.Unlock()
}
