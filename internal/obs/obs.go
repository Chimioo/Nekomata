package obs

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	pemRe   = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`)
	secretK = regexp.MustCompile(`(?i)(api[_-]?key|token|secret|passwd|password|auth|bearer)\s*[:=]\s*([^\s",;]+)`)
	highEnt = regexp.MustCompile(`\b[A-Za-z0-9_\-+/=]{32,}\b`)
	bearerRe = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9_\-.~+/=]{8,}`)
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
	mu   sync.Mutex
	path string
}

func NewAudit(path string) *Audit { return &Audit{path: path} }

func (a *Audit) Append(rec map[string]any) {
	if a.path == "" {
		return
	}
	rec["at"] = time.Now().UTC().UnixMilli()
	b, _ := json.Marshal(rec)
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := os.OpenFile(a.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// DoctorCheck is one doctor(1) result (Plan 15 S1/16).
type DoctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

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
	var mem string
	out = append(out, DoctorCheck{"sandbox", "warn", fmt.Sprintf("capability=none sandbox=%s", mem)})
	return out
}

var _ = strings.ToLower

