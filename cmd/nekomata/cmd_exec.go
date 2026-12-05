package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"

	"nekomata/api"
	"nekomata/internal/domain"
)

func runExec(args []string) {
	fs := flag.NewFlagSet("exec", flag.ExitOnError)
	project := fs.String("project", ".", "project directory")
	fs.StringVar(project, "p", ".", "project directory (shorthand)")
	message := fs.String("message", "", "message to send")
	fs.StringVar(message, "m", "", "message to send (shorthand)")
	threadID := fs.String("thread", "", "existing thread id to continue")
	fs.StringVar(threadID, "t", "", "existing thread id (shorthand)")
	providerID := fs.String("provider", "", "provider id (defaults to profiles.default)")
	model := fs.String("model", "", "model id")
	auto := fs.Bool("auto", false, "auto-approve tool calls and allow writes for this run")
	trust := fs.Bool("trust", false, "persist workspace trust before running")
	jsonOut := fs.Bool("json", false, "emit NDJSON events")
	_ = fs.Parse(args)
	if *message == "" && fs.NArg() > 0 {
		*message = strings.Join(fs.Args(), " ")
	}
	if strings.TrimSpace(*message) == "" {
		fmt.Fprintln(os.Stderr, "exec: --message is required")
		os.Exit(2)
	}
	b, err := buildCore(*project)
	if err != nil {
		fmt.Fprintln(os.Stderr, "exec:", err)
		os.Exit(1)
	}
	defer b.St.Close()

	if *trust {
		if err := b.Svc.ApproveTrust("default", "cli-exec"); err != nil {
			fmt.Fprintln(os.Stderr, "exec trust:", err)
			os.Exit(1)
		}
	}
	if *auto {
		b.Svc.Trusted = true
		b.Rt.PermMode = "auto"
		b.Rt.Approver = autoApprover{}
	} else {
		b.Rt.Approver = &stdinApprover{}
	}
	b.Elicitor.Set(&stdinElicitor{})

	var outMu sync.Mutex
	streamed := false
	var turnErr string
	b.Rt.EventSink = func(tid, method string, params map[string]any) {
		outMu.Lock()
		defer outMu.Unlock()
		if *jsonOut {
			line, _ := json.Marshal(map[string]any{"thread_id": tid, "method": method, "params": params})
			fmt.Println(string(line))
			return
		}
		switch method {
		case "item/delta":
			if kind, _ := params["kind"].(string); kind == "reasoning" {
				return
			}
			if d, ok := params["delta"].(string); ok && d != "" {
				fmt.Print(d)
				streamed = true
			}
		case "item/completed":
			m, _ := params["item"].(map[string]any)
			kind, _ := m["kind"].(string)
			payload, _ := m["payload"].(map[string]any)
			switch kind {
			case string(domain.KindToolCall):
				name, _ := payload["name"].(string)
				fmt.Fprintf(os.Stderr, "\n[tool] %s\n", name)
			case string(domain.KindToolResult):
				name, _ := payload["name"].(string)
				okVal, _ := payload["ok"].(bool)
				status := "ok"
				if !okVal {
					status = "error"
				}
				fmt.Fprintf(os.Stderr, "[tool_result] %s (%s)\n", name, status)
			case string(domain.KindAssistantMessage):
				if !streamed {
					if t, _ := payload["text"].(string); t != "" {
						fmt.Print(t)
						streamed = true
					}
				}
			}
		case "turn/failed":
			if r, _ := params["reason"].(string); r != "" {
				turnErr = r
			}
		}
	}

	tid := *threadID
	if tid == "" {
		th, err := b.Svc.CreateThread("default", "exec")
		if err != nil {
			fmt.Fprintln(os.Stderr, "exec:", err)
			os.Exit(1)
		}
		tid = th.ID
	}

	// Capture existing item count so fallback printing only shows new items.
	_, beforeItems, _ := b.Svc.ReadThread(tid, 0, 2000)
	beforeLen := len(beforeItems)

	turnID, err := b.Svc.StartTurn(tid, *message, *providerID, *model)
	if err != nil {
		fmt.Fprintln(os.Stderr, "exec:", err)
		os.Exit(1)
	}
	if *jsonOut {
		line, _ := json.Marshal(map[string]any{"thread_id": tid, "turn_id": turnID, "method": "exec/done"})
		fmt.Println(string(line))
		if turnErr != "" {
			os.Exit(1)
		}
		return
	}
	if streamed {
		fmt.Println()
	} else {
		_, items, _ := b.Svc.ReadThread(tid, 0, 2000)
		if beforeLen < len(items) {
			items = items[beforeLen:]
		}
		for _, it := range items {
			if it.Kind == domain.KindAssistantMessage {
				if t, ok := it.Payload["text"].(string); ok && t != "" {
					fmt.Println(t)
				}
			} else if it.Kind == domain.KindNotice {
				if t, ok := it.Payload["text"].(string); ok && t != "" {
					fmt.Fprintf(os.Stderr, "[notice] %s\n", t)
				}
			}
		}
	}
	if turnErr != "" {
		fmt.Fprintln(os.Stderr, "exec failed:", turnErr)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "thread=%s turn=%s\n", tid, turnID)
}

type autoApprover struct{}

func (autoApprover) RequestApproval(_ context.Context, _, _ string, _ map[string]any) (bool, error) {
	return true, nil
}

type stdinApprover struct {
	mu sync.Mutex
}

func (a *stdinApprover) RequestApproval(ctx context.Context, _, toolName string, req map[string]any) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !isInteractiveStdin() {
		return false, fmt.Errorf("approval required for %s (pass --auto to auto-approve)", toolName)
	}
	summary, _ := req["summary"].(string)
	if summary == "" {
		summary = toolName
	}
	fmt.Fprintf(os.Stderr, "\n[approval] %s — allow? [y/N]: ", summary)
	ch := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		if sc.Scan() {
			ch <- strings.TrimSpace(sc.Text())
		} else {
			ch <- ""
		}
	}()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case ans := <-ch:
		ans = strings.ToLower(ans)
		return ans == "y" || ans == "yes", nil
	}
}

type stdinElicitor struct {
	mu sync.Mutex
}

func (e *stdinElicitor) Ask(ctx context.Context, prompt string, options []string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !isInteractiveStdin() {
		return "", fmt.Errorf("ask_user requires interactive stdin")
	}
	fmt.Fprintf(os.Stderr, "\n[question] %s\n", prompt)
	for i, opt := range options {
		fmt.Fprintf(os.Stderr, "  %d) %s\n", i+1, opt)
	}
	fmt.Fprint(os.Stderr, "Answer: ")
	ch := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		if sc.Scan() {
			ch <- strings.TrimSpace(sc.Text())
		} else {
			ch <- ""
		}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case ans := <-ch:
		return ans, nil
	}
}

func isInteractiveStdin() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// Keep api import referenced for future typed event helpers if needed.
var _ = api.Protocol
