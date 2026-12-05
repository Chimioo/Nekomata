package obs

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

var (
	pemRe    = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`)
	secretK  = regexp.MustCompile(`(?i)(api[_-]?key|token|secret|passwd|password|auth|bearer)\s*[:=]\s*([^\s",;]+)`)
	highEnt  = regexp.MustCompile(`\b[A-Za-z0-9_\-+/=]{32,}\b`)
	bearerRe = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9_\-.~+/=]{8,}`)
	// Per-boot loopback UI token (M5 Keystore custody): JSON-quoted values
	// are not covered by secretK (the quote breaks its separator match),
	// so mask the key explicitly. The gateway also excludes initialize
	// params carrying the token from audit records entirely.
	bootstrapRe = regexp.MustCompile(`(?i)"bootstrap_token"\s*:\s*"[^"]*"`)
)

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "...[truncated]"
}

// Redact is the single redaction implementation (Plan 08 S5, 15 S1).
// Covers headers/query/url/body/hook output: case-insensitive key names,
// secret:// values, PEM blocks, bearer tokens, high-entropy strings.
// External input is truncated to 2k before redaction.
func Redact(s string) string {
	if len(s) > 2048 {
		s = s[:2048] + "...[truncated]"
	}
	out := pemRe.ReplaceAllString(s, "[REDACTED-PEM]")
	out = secretK.ReplaceAllString(out, "$1=[REDACTED]")
	out = bootstrapRe.ReplaceAllString(out, `"bootstrap_token":"[REDACTED]"`)
	out = bearerRe.ReplaceAllString(out, "Bearer [REDACTED]")
	// secret://name-or-value -> secret://[REDACTED]
	out = regexp.MustCompile(`secret://[^\s",;]+`).ReplaceAllString(out, "secret://[REDACTED]")
	// mask long high-entropy tokens but keep short words readable
	out = highEnt.ReplaceAllStringFunc(out, func(m string) string {
		if len(m) >= 40 {
			return m[:4] + "...[REDACTED]"
		}
		if looksToken(m) {
			return "[REDACTED]"
		}
		return m
	})
	return out
}

func looksToken(m string) bool {
	up, lo, dig := 0, 0, 0
	for _, c := range m {
		switch {
		case c >= 'A' && c <= 'Z':
			up++
		case c >= 'a' && c <= 'z':
			lo++
		case c >= '0' && c <= '9':
			dig++
		}
	}
	return up > 0 && lo > 0 && dig > 0
}

// Logger returns a slog JSON logger writing to stderr (Plan 15 S1).
func Logger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// Audit appends one JSONL record (Plan 15 S1: audit is append-only JSONL).
type Audit struct {
	mu      sync.Mutex
	path    string
	MaxBytes int64 // rotate threshold; <=0 defaults to 8MB
}

func NewAudit(path string) *Audit { return &Audit{path: path, MaxBytes: 8 << 20} }

func (a *Audit) Append(rec map[string]any) {
	if a.path == "" {
		return
	}
	rec["at"] = time.Now().UTC().UnixMilli()
	b, _ := json.Marshal(rec)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.MaxBytes <= 0 {
		a.MaxBytes = 8 << 20
	}
	if st, err := os.Stat(a.path); err == nil && st.Size() >= a.MaxBytes {
		_ = os.Rename(a.path, a.path+".1")
	}
	f, err := os.OpenFile(a.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// RequestSnapshot is one redacted provider request record (Plan 08 §5).
type RequestSnapshot struct {
	ThreadID    string         `json:"thread_id"`
	TurnID      string         `json:"turn_id"`
	Provider    string         `json:"provider"`
	Model       string         `json:"model"`
	ReqHash     string         `json:"req_hash"`
	RedactedReq string         `json:"redacted_req"`
	RespHead    string         `json:"resp_head"`
	Usage       map[string]any `json:"usage,omitempty"`
	LatencyMs   int64          `json:"latency_ms"`
	At          int64          `json:"at"`
	Unpriced    bool           `json:"unpriced,omitempty"`
}

// Inspector keeps the last N redacted request snapshots with a TTL.
type Inspector struct {
	mu    sync.Mutex
	Max   int
	TTL   time.Duration
	items []RequestSnapshot
}

func NewInspector(max int, ttl time.Duration) *Inspector {
	if max <= 0 {
		max = 20
	}
	return &Inspector{Max: max, TTL: ttl}
}

func (i *Inspector) Add(s RequestSnapshot) {
	if s.At == 0 {
		s.At = time.Now().UTC().UnixMilli()
	}
	s.RedactedReq = Redact(s.RedactedReq)
	s.RespHead = Redact(s.RespHead)
	i.mu.Lock()
	defer i.mu.Unlock()
	i.items = append(i.items, s)
	i.pruneLocked()
	if len(i.items) > i.Max {
		i.items = i.items[len(i.items)-i.Max:]
	}
}

func (i *Inspector) pruneLocked() {
	if i.TTL <= 0 {
		return
	}
	cut := time.Now().Add(-i.TTL).UnixMilli()
	kept := i.items[:0]
	for _, s := range i.items {
		if s.At >= cut {
			kept = append(kept, s)
		}
	}
	i.items = kept
}

// List returns snapshots for a thread ("" = all), newest last.
func (i *Inspector) List(threadID string) []RequestSnapshot {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.pruneLocked()
	var out []RequestSnapshot
	for _, s := range i.items {
		if threadID == "" || s.ThreadID == threadID {
			out = append(out, s)
		}
	}
	return out
}

// DoctorCheck is one doctor(1) result (Plan 15 S1/16).
type DoctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok|warn|fail
	Detail string `json:"detail"`
}

// Doctor runs local self-checks. Exit-code mapping is handled by the CLI:
// any fail -> 2, else any warn -> 1, else 0.
func Doctor() []DoctorCheck {
	var out []DoctorCheck
	tmp := os.TempDir()
	f, err := os.CreateTemp(tmp, "nekomata-doc-*")
	if err != nil {
		out = append(out, DoctorCheck{"writable", "fail", Redact(err.Error())})
	} else {
		_ = f.Close()
		_ = os.Remove(f.Name())
		out = append(out, DoctorCheck{"writable", "ok", truncate(tmp, 200)})
	}
	if free, err := freeBytes(tmp); err == nil {
		switch {
		case free < 100*1024*1024:
			out = append(out, DoctorCheck{"disk", "fail", fmt.Sprintf("%d MB free", free/1024/1024)})
		case free < 1024*1024*1024:
			out = append(out, DoctorCheck{"disk", "warn", fmt.Sprintf("%d MB free", free/1024/1024)})
		default:
			out = append(out, DoctorCheck{"disk", "ok", fmt.Sprintf("%d MB free", free/1024/1024)})
		}
	} else {
		out = append(out, DoctorCheck{"disk", "warn", "free space unknown"})
	}
	// Sandbox capability is reported truthfully; Windows/Android P1 use path
	// guards + approvals, which is a warning rather than a failure.
	sandbox := "none"
	status := "warn"
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		status = "warn"
	}
	out = append(out, DoctorCheck{"sandbox", status, "capability=" + sandbox + " (approval + path guard active)"})
	// DNS/CA reachability (informational; offline is a warning).
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var r net.Resolver
	if _, err := r.LookupHost(ctx, "example.com"); err != nil {
		out = append(out, DoctorCheck{"dns", "warn", Redact(err.Error())})
	} else {
		out = append(out, DoctorCheck{"dns", "ok", "resolver reachable"})
	}
	// Local clock sanity: year must be plausible for TLS/HTTP signing.
	y := time.Now().UTC().Year()
	if y < 2024 || y > 2100 {
		out = append(out, DoctorCheck{"clock", "fail", fmt.Sprintf("system year %d", y)})
	} else {
		out = append(out, DoctorCheck{"clock", "ok", time.Now().UTC().Format(time.RFC3339)})
	}
	return out
}

var _ = strings.ToLower
