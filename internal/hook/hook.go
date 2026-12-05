package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	nex "nekomata/internal/exec"
	"nekomata/internal/obs"
)

// Hook is one configured handler (Plan 11 S4).
type Hook struct {
	Name    string
	Event   string
	Matcher Matcher
	Type    string // command|http|builtin
	Command string
	URL     string
	Builtin string
	Timeout time.Duration
	OnError string // fail_open|fail_closed
	Enabled bool
	Scope   string // global|project|session
}

// Matcher selects events (Plan 11 S3). Empty = match all.
type Matcher struct {
	Tool      string
	Path      string
	MCPServer string
}

// Decision is the parsed stdout JSON (all fields optional, Plan 11 S2).
type Decision struct {
	Decision          string         `json:"decision"`
	Reason            string         `json:"reason"`
	UpdatedInput      map[string]any `json:"updated_input"`
	AdditionalContext string         `json:"additional_context"`
	SystemMessage     string         `json:"system_message"`
	SuppressOutput    bool           `json:"suppress_output"`
}

// RunReport is one hook execution record (feeds hook_run Item).
type RunReport struct {
	Hook      string
	Event     string
	ExitCode  int
	LatencyMs int64
	Decision  Decision
}

// Builtin registry (Plan 11 S2: secret scan, gofmt, ...).
var builtins = map[string]func(ctx context.Context, event string, payload map[string]any) (Decision, error){}

// RegisterBuiltin adds an in-process handler (never times out beyond 5s cap).
func RegisterBuiltin(name string, fn func(ctx context.Context, event string, payload map[string]any) (Decision, error)) {
	builtins[name] = fn
}

// Engine runs hooks for events (Plan 11 S3).
type Engine struct {
	mu    sync.Mutex
	hooks []Hook
	HTTP  *http.Client
	// Env supplies NEKOMATA_* vars; nil = os.Environ base.
	Workdir string
}

func NewEngine() *Engine {
	return &Engine{HTTP: obs.NewSSRFClient(15*time.Second, true)}
}

func (e *Engine) Register(h Hook) {
	if h.Timeout <= 0 {
		h.Timeout = 10 * time.Second
	}
	if h.OnError == "" {
		h.OnError = "fail_open"
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.hooks = append(e.hooks, h)
}

func (e *Engine) matching(event string, payload map[string]any) []Hook {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []Hook
	for _, h := range e.hooks {
		if !h.Enabled {
			continue
		}
		if h.Event != event {
			continue
		}
		if !matchHook(h.Matcher, payload) {
			continue
		}
		out = append(out, h)
	}
	return out
}

// Run executes matching hooks: command/http concurrently (cap 8),
// updated_input applied serially in scope order global->project->session.
func (e *Engine) Run(ctx context.Context, event string, payload map[string]any) ([]RunReport, map[string]any, Decision) {
	matched := e.matching(event, payload)
	sort.SliceStable(matched, func(i, j int) bool { return scopeRank(matched[i].Scope) < scopeRank(matched[j].Scope) })
	type res struct {
		idx int
		rep RunReport
		err error
	}
	ch := make(chan res, len(matched))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, h := range matched {
		if rewritesInput(event) {
			// serial to preserve updated_input stacking order
			rep, err := e.execOne(ctx, h, event, payload)
			ch <- res{i, rep, err}
			continue
		}
		wg.Add(1)
		go func(i int, h Hook) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			rep, err := e.execOne(ctx, h, event, payload)
			ch <- res{i, rep, err}
		}(i, h)
	}
	wg.Wait()
	close(ch)
	byIdx := map[int]RunReport{}
	var errs []error
	for r := range ch {
		if r.err != nil {
			errs = append(errs, r.err)
			continue
		}
		byIdx[r.idx] = r.rep
	}
	// deterministic merge order by hook name for additional_context (cache-friendly)
	reps := make([]RunReport, 0, len(byIdx))
	for _, r := range byIdx {
		reps = append(reps, r)
	}
	sort.Slice(reps, func(i, j int) bool { return reps[i].Hook < reps[j].Hook })

	merged := Decision{Decision: "allow"}
	input := cloneMap(payload)
	var ctxParts []string
	for _, h := range matched {
		rep, ok := byIdx[idxOf(matched, h)]
		if !ok {
			// errored hook: fail_open skips, fail_closed denies
			if h.OnError == "fail_closed" {
				merged.Decision = "deny"
				merged.Reason = "hook error (fail_closed): " + h.Name
			}
			continue
		}
		merged = mergeDecision(merged, rep.Decision)
		if rewritesInput(event) && len(rep.Decision.UpdatedInput) > 0 {
			for k, v := range rep.Decision.UpdatedInput {
				input[k] = v
			}
		}
		if rep.Decision.AdditionalContext != "" {
			ctxParts = append(ctxParts, rep.Decision.AdditionalContext)
		}
	}
	_ = errs
	if len(ctxParts) > 0 {
		merged.AdditionalContext = strings.Join(ctxParts, "\n\n")
	}
	return reps, input, merged
}

func idxOf(hs []Hook, h Hook) int {
	for i, x := range hs {
		if x.Name == h.Name && x.Event == h.Event {
			return i
		}
	}
	return -1
}

func rewritesInput(event string) bool {
	return event == "user_prompt_submit" || event == "pre_tool_use"
}

func scopeRank(s string) int {
	switch s {
	case "global":
		return 0
	case "project":
		return 1
	case "session":
		return 2
	}
	return 3
}

// mergeDecision: deny > ask > allow; block > continue (Plan 11 S3).
// Downgrade-only is enforced by the caller comparing against perm (see perm.CapHook).
func mergeDecision(a, b Decision) Decision {
	rank := func(d string) int {
		switch d {
		case "deny", "block":
			return 3
		case "ask":
			return 2
		case "allow", "continue", "":
			return 1
		}
		return 1
	}
	out := a
	if rank(b.Decision) > rank(a.Decision) && b.Decision != "" {
		out.Decision = b.Decision
		out.Reason = b.Reason
	}
	if b.SuppressOutput {
		out.SuppressOutput = true
	}
	if b.SystemMessage != "" {
		out.SystemMessage = b.SystemMessage
	}
	return out
}

func (e *Engine) execOne(ctx context.Context, h Hook, event string, payload map[string]any) (RunReport, error) {
	t0 := time.Now()
	rep := RunReport{Hook: h.Name, Event: event}
	switch h.Type {
	case "builtin":
		fn, ok := builtins[h.Builtin]
		if !ok {
			return rep, fmt.Errorf("unknown builtin: %s", h.Builtin)
		}
		bctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		type bout struct {
			d   Decision
			err error
		}
		bch := make(chan bout, 1)
		go func() { d, err := fn(bctx, event, payload); bch <- bout{d, err} }()
		select {
		case r := <-bch:
			rep.LatencyMs = time.Since(t0).Milliseconds()
			if r.err != nil {
				rep.ExitCode = 1
				return rep, r.err
			}
			rep.Decision = r.d
			return rep, nil
		case <-bctx.Done():
			rep.LatencyMs = time.Since(t0).Milliseconds()
			rep.ExitCode = 124
			return rep, fmt.Errorf("hook timeout: %s", h.Name)
		}
	case "http":
		d, code, err := e.execHTTP(ctx, h, event, payload)
		rep.LatencyMs = time.Since(t0).Milliseconds()
		rep.ExitCode = code
		if err != nil {
			return rep, err
		}
		rep.Decision = d
		return rep, nil
	default: // command
		return e.execCommand(ctx, h, event, payload, t0)
	}
}

func (e *Engine) execCommand(ctx context.Context, h Hook, event string, payload map[string]any, t0 time.Time) (RunReport, error) {
	rep := RunReport{Hook: h.Name, Event: event}
	stdin, _ := json.Marshal(map[string]any{"event": event, "payload": payload})
	cctx, cancel := context.WithTimeout(ctx, h.Timeout)
	defer cancel()
	parts := strings.Fields(h.Command)
	if len(parts) == 0 {
		return rep, fmt.Errorf("empty command")
	}
	cmd := exec.CommandContext(cctx, parts[0], parts[1:]...)
	nex.HideWindow(cmd)
	if e.Workdir != "" {
		cmd.Dir = e.Workdir
	}
	cmd.Env = append(os.Environ(), "NEKOMATA_EVENT="+event)
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	rep.LatencyMs = time.Since(t0).Milliseconds()
	if cctx.Err() == context.DeadlineExceeded {
		rep.ExitCode = 124
		return rep, fmt.Errorf("hook timeout: %s", h.Name)
	}
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			rep.ExitCode = ee.ExitCode()
		} else {
			rep.ExitCode = 1
		}
		// exit 2 = blocking with stderr feedback; others = non-blocking error
		if rep.ExitCode == 2 {
			rep.Decision = Decision{Decision: "deny", Reason: strings.TrimSpace(stderr.String())}
			return rep, nil
		}
		return rep, fmt.Errorf("hook %s exit %d: %s", h.Name, rep.ExitCode, strings.TrimSpace(stderr.String()))
	}
	rep.ExitCode = 0
	var d Decision
	if out := bytes.TrimSpace(stdout.Bytes()); len(out) > 0 {
		if err := json.Unmarshal(out, &d); err != nil {
			return rep, fmt.Errorf("hook %s bad JSON: %v", h.Name, err)
		}
	} else {
		d.Decision = "allow"
	}
	rep.Decision = d
	return rep, nil
}

func (e *Engine) execHTTP(ctx context.Context, h Hook, event string, payload map[string]any) (Decision, int, error) {
	body, _ := json.Marshal(map[string]any{"event": event, "payload": payload})
	u, err := url.Parse(h.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return Decision{}, 0, fmt.Errorf("hook %s bad url", h.Name)
	}
	// User-configured hooks may target local sidecars (loopback allowed) but
	// never LAN/cloud-metadata (SSRF protection).
	if err := obs.CheckOutboundHost(ctx, u.Hostname(), true); err != nil {
		return Decision{}, 0, fmt.Errorf("hook %s blocked: %v", h.Name, err)
	}
	var last error
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, "POST", h.URL, bytes.NewReader(body))
		if err != nil {
			return Decision{}, 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := e.HTTP.Do(req)
		if err != nil {
			last = err
			continue
		}
		defer resp.Body.Close()
		var d Decision
		if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
			return Decision{}, resp.StatusCode, fmt.Errorf("hook http bad JSON: %v", err)
		}
		return d, resp.StatusCode, nil
	}
	return Decision{}, 0, last
}

// matchHook: tool/path/mcpServer globs (Plan 11 S3).
func matchHook(m Matcher, payload map[string]any) bool {
	if m.Tool != "" {
		t, _ := payload["tool"].(string)
		if t == "" {
			t, _ = payload["name"].(string)
		}
		if ok, _ := filepath.Match(m.Tool, t); !ok && t != m.Tool {
			return false
		}
	}
	if m.Path != "" {
		p, _ := payload["path"].(string)
		if ok, _ := filepath.Match(m.Path, p); !ok && !globStar(m.Path, p) {
			return false
		}
	}
	if m.MCPServer != "" {
		s, _ := payload["mcp_server"].(string)
		if ok, _ := filepath.Match(m.MCPServer, s); !ok && s != m.MCPServer {
			return false
		}
	}
	return true
}

func globStar(pattern, s string) bool {
	if !strings.Contains(pattern, "*") {
		return false
	}
	parts := strings.Split(pattern, "**")
	idx := 0
	for _, p := range parts {
		p = strings.ReplaceAll(p, "*", "")
		if p == "" {
			continue
		}
		pos := strings.Index(s[idx:], p)
		if pos < 0 {
			return false
		}
		idx += pos + len(p)
	}
	return true
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
