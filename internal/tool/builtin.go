package tool

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"nekomata/internal/obs"
)

type Annotations struct {
	ReadOnly    bool
	Destructive bool
	Idempotent  bool
	OpenWorld   bool
}

type Spec struct {
	Name        string
	Description string
	Schema      string
	Annotations Annotations
}

type Resolver interface {
	Resolve(p string) (string, error)
}

// WriteResolver is implemented by workspace sessions to reject writes under
// read-only roots (skill roots). doWrite/doEdit prefer it when available.
type WriteResolver interface {
	ResolveForWrite(p string) (string, error)
}

// ContextResolver is optionally implemented by workspace managers to route
// each tool call through the calling turn's workspace (opencode worktree
// analogue). When present it wins over Resolve.
type ContextResolver interface {
	ResolveContext(ctx context.Context, p string) (string, error)
}

// ContextWriteResolver is the write counterpart of ContextResolver.
type ContextWriteResolver interface {
	ResolveForWriteContext(ctx context.Context, p string) (string, error)
}

func resolvePath(ctx context.Context, r Resolver, p string) (string, error) {
	if cr, ok := r.(ContextResolver); ok {
		return cr.ResolveContext(ctx, p)
	}
	return r.Resolve(p)
}

func resolveWrite(ctx context.Context, r Resolver, p string) (string, error) {
	if cwr, ok := r.(ContextWriteResolver); ok {
		return cwr.ResolveForWriteContext(ctx, p)
	}
	if wr, ok := r.(WriteResolver); ok {
		return wr.ResolveForWrite(p)
	}
	return r.Resolve(p)
}

// ShellRunner executes a command in the sandboxed executor (see Plan 14 §5).
type ShellRunner interface {
	Run(ctx context.Context, command, cwd string, env []string, timeout time.Duration) (stdout, stderr string, exitCode int, err error)
}

// BlobWriter stores oversized tool output; returns the content sha256.
type BlobWriter interface {
	Put(ctx context.Context, text string) (sha256 string, err error)
}

// Elicitor backs ask_user (Plan 07 §2).
type Elicitor interface {
	Ask(ctx context.Context, prompt string, options []string) (string, error)
}

// MemoryAccess backs memory_write / memory_search / thread_search.
type MemoryAccess interface {
	WriteMemory(ctx context.Context, kind, content string) (id string, err error)
	SearchMemory(ctx context.Context, query string, limit int) ([]string, error)
	SearchThreads(ctx context.Context, query string, limit int) ([]string, error)
}

// BuiltinOptions injects side-effecting dependencies (kept interface-only to
// preserve the dependency rules in Plan 00 §2).
type BuiltinOptions struct {
	Runner              ShellRunner
	HTTP                HTTPDoer
	Blob                BlobWriter
	Elicitor            Elicitor
	Memory              MemoryAccess
	AllowPrivateNetwork bool
	MaxReadBytes        int64
}

type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

var builtinEnvKey = struct{}{}

// WithEnv attaches dependencies to a tool invocation context.
func WithEnv(ctx context.Context, o BuiltinOptions) context.Context {
	return context.WithValue(ctx, builtinEnvKey, o)
}

func envFrom(ctx context.Context) BuiltinOptions {
	if v, ok := ctx.Value(builtinEnvKey).(BuiltinOptions); ok {
		return v
	}
	return BuiltinOptions{}
}

func IsSerial(a Annotations, needsApproval bool) bool {
	if needsApproval {
		return true
	}
	return a.Destructive || a.OpenWorld || !a.Idempotent
}

func CleanName(name string) string {
	lower := strings.ToLower(name)
	var b strings.Builder
	for _, r := range lower {
		if (r >= 97 && r <= 122) || (r >= 48 && r <= 57) || r == 95 {
			b.WriteRune(r)
		} else {
			b.WriteRune(95)
		}
	}
	s := b.String()
	if len(s) <= 64 {
		return s
	}
	sum := sha256.Sum256([]byte(name))
	return s[:56] + "_" + hex.EncodeToString(sum[:])[:7]
}

func Truncate(s string) (string, bool) {
	if len(s) <= 64*1024 {
		return s, false
	}
	head := s[:16*1024]
	tail := s[len(s)-16*1024:]
	sum := sha256.Sum256([]byte(s))
	return head + "\n...[truncated " + fmt.Sprint(len(s)) + " bytes -> blob:" + hex.EncodeToString(sum[:])[:16] + "]...\n" + tail, true
}

func builtinSpecs() []Tool {
	return []Tool{
		{Name: "read", Description: "Read a file or list a directory. Args: path, offset?, limit?", ReadOnly: true, Idempotent: true,
			SchemaJSON: `{"type":"object","properties":{"path":{"type":"string"},"offset":{"type":"integer"},"limit":{"type":"integer"},"as":{"type":"string"}},"required":["path"]}`},
		{Name: "grep", Description: "Search text in files. Args: pattern, path?, include?, literal?, caseSensitive?", ReadOnly: true, Idempotent: true,
			SchemaJSON: `{"type":"object","properties":{"pattern":{"type":"string"},"path":{"type":"string"},"include":{"type":"string"},"literal":{"type":"boolean"},"caseSensitive":{"type":"boolean"}},"required":["pattern"]}`},
		{Name: "glob", Description: "Find files by doublestar pattern. Args: pattern, root?", ReadOnly: true, Idempotent: true,
			SchemaJSON: `{"type":"object","properties":{"pattern":{"type":"string"},"root":{"type":"string"}},"required":["pattern"]}`},
		{Name: "write", Description: "Create or overwrite a file. Existing file requires overwrite=true. Args: path, content, overwrite?, createDirs?",
			SchemaJSON: `{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"},"overwrite":{"type":"boolean"},"createDirs":{"type":"boolean"}},"required":["path","content"]}`},
		{Name: "edit", Description: "Apply a precise patch; oldString must match uniquely. Args: path, oldString, newString, replaceAll?, mtime_ms?",
			SchemaJSON: `{"type":"object","properties":{"path":{"type":"string"},"oldString":{"type":"string"},"newString":{"type":"string"},"replaceAll":{"type":"boolean"},"mtime_ms":{"type":"integer"}},"required":["path","oldString","newString"]}`},
		{Name: "shell", Description: "Run a command in the sandbox. Args: command, cwd?, timeout?(seconds), env?", OpenWorld: true, Destructive: true,
			SchemaJSON: `{"type":"object","properties":{"command":{"type":"string"},"cwd":{"type":"string"},"timeout":{"type":"number"},"env":{"type":"array","items":{"type":"string"}}},"required":["command"]}`},
		{Name: "web_fetch", Description: "Fetch a URL and return Markdown text. Args: url, maxBytes?", ReadOnly: true, OpenWorld: true,
			SchemaJSON: `{"type":"object","properties":{"url":{"type":"string"},"maxBytes":{"type":"integer"}},"required":["url"]}`},
		{Name: "ask_user", Description: "Ask the user a question and wait for an answer. Args: question, options?", ReadOnly: true, Idempotent: true,
			SchemaJSON: `{"type":"object","properties":{"question":{"type":"string"},"options":{"type":"array","items":{"type":"string"}}},"required":["question"]}`},
	}
}

// NewBuiltin returns the built-in registry (Plan 07 §2).
func NewBuiltin(r Resolver) *DynamicRegistry {
	return NewBuiltinWithOptions(r, BuiltinOptions{})
}

func NewBuiltinWithOptions(r Resolver, o BuiltinOptions) *DynamicRegistry {
	reg := NewDynamic()
	for _, t := range builtinSpecs() {
		t := t
		_ = reg.Register(t, func(ctx context.Context, c Call) (Result, error) {
			return runBuiltin(ctx, r, o, c)
		})
	}
	if o.Memory != nil {
		for _, t := range []Tool{
			{Name: "memory_write", Description: "Write an atomic memory fact. Args: kind, content"},
			{Name: "memory_search", Description: "Search memory. Args: query, limit?", ReadOnly: true, Idempotent: true},
			{Name: "thread_search", Description: "Search past thread text. Args: query, limit?", ReadOnly: true, Idempotent: true},
		} {
			t := t
			_ = reg.Register(t, func(ctx context.Context, c Call) (Result, error) {
				return runBuiltin(ctx, r, o, c)
			})
		}
	}
	return reg
}

func args(c Call) map[string]any {
	var m map[string]any
	_ = json.Unmarshal([]byte(c.ArgsJSON), &m)
	if m == nil {
		m = map[string]any{}
	}
	return m
}

func str(m map[string]any, k string) string { v, _ := m[k].(string); return v }
func num(m map[string]any, k string) int64 {
	switch v := m[k].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	}
	return 0
}
func truth(m map[string]any, k string) bool { v, _ := m[k].(bool); return v }

func runBuiltin(ctx context.Context, r Resolver, o BuiltinOptions, c Call) (Result, error) {
	// Per-invocation context env overrides construction-time defaults.
	if e := envFrom(ctx); e.Runner != nil || e.Blob != nil || e.HTTP != nil || e.Elicitor != nil || e.Memory != nil || e.AllowPrivateNetwork {
		o = e
	}
	t0 := time.Now()
	a := args(c)
	text, errText, blobs := "", "", []string(nil)
	switch c.Name {
	case "read":
		text, errText = doRead(ctx, r, a, o)
	case "write":
		text, errText = doWrite(ctx, r, a)
	case "edit":
		text, errText = doEdit(ctx, r, a)
	case "grep":
		text, errText = doGrep(ctx, r, a)
	case "glob":
		text, errText = doGlob(ctx, r, a)
	case "shell":
		text, errText = doShell(ctx, r, a, o)
	case "web_fetch":
		text, errText = doWebFetch(ctx, a, o)
	case "ask_user":
		if o.Elicitor == nil {
			errText = "ask_user unavailable: no elicitor"
		} else {
			ans, err := o.Elicitor.Ask(ctx, str(a, "question"), stringList(a["options"]))
			if err != nil {
				errText = err.Error()
			} else {
				text = ans
			}
		}
	case "memory_write":
		if o.Memory == nil {
			errText = "memory unavailable"
		} else {
			id, err := o.Memory.WriteMemory(ctx, str(a, "kind"), str(a, "content"))
			if err != nil {
				errText = err.Error()
			} else {
				text = "memory saved: " + id
			}
		}
	case "memory_search":
		if o.Memory == nil {
			errText = "memory unavailable"
		} else {
			limit := int(num(a, "limit"))
			res, err := o.Memory.SearchMemory(ctx, str(a, "query"), limit)
			if err != nil {
				errText = err.Error()
			} else {
				text = strings.Join(res, "\n")
			}
		}
	case "thread_search":
		if o.Memory == nil {
			errText = "memory unavailable"
		} else {
			limit := int(num(a, "limit"))
			res, err := o.Memory.SearchThreads(ctx, str(a, "query"), limit)
			if err != nil {
				errText = err.Error()
			} else {
				text = strings.Join(res, "\n")
			}
		}
	default:
		errText = "unknown tool: " + c.Name
	}
	if ctx.Err() != nil && errText == "" {
		errText = ctx.Err().Error()
	}
	if errText != "" {
		return Result{CallID: c.CallID, Name: c.Name, OK: false, Error: errText, LatencyMs: time.Since(t0).Milliseconds()}, nil
	}
	orig := text
	text, trunc := Truncate(text)
	if trunc {
		blobs = []string{shaHex(orig)}
		if o.Blob != nil {
			if sha, err := o.Blob.Put(ctx, orig); err == nil {
				blobs = []string{sha}
			}
		} else if r != nil {
			// Best-effort local blob file even without a store.
			_ = writeLocalBlob(orig)
		}
	}
	return Result{CallID: c.CallID, Name: c.Name, OK: true, Text: text, Truncated: trunc, Blobs: blobs, LatencyMs: time.Since(t0).Milliseconds()}, nil
}

func shaHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func writeLocalBlob(s string) error {
	dir := filepath.Join(os.TempDir(), "nekomata-blobs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, shaHex(s)), []byte(s), 0600)
}

func doRead(ctx context.Context, r Resolver, a map[string]any, o BuiltinOptions) (string, string) {
	p := str(a, "path")
	if p == "" {
		return "", "path required"
	}
	real, err := resolvePath(ctx, r, p)
	if err != nil {
		return "", err.Error()
	}
	fi, err := os.Stat(real)
	if err != nil {
		return "", err.Error()
	}
	if fi.IsDir() {
		ents, err := os.ReadDir(real)
		if err != nil {
			return "", err.Error()
		}
		sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
		offset := int(num(a, "offset"))
		limit := int(num(a, "limit"))
		if limit <= 0 || limit > 200 {
			limit = 200
		}
		var out []string
		for i, e := range ents {
			if i < offset {
				continue
			}
			if len(out) >= limit {
				out = append(out, "...[truncated]")
				break
			}
			name := e.Name()
			if e.IsDir() {
				name += "/"
			}
			out = append(out, name)
		}
		return strings.Join(out, "\n"), ""
	}
	max := o.MaxReadBytes
	if max <= 0 {
		max = 2 * 1024 * 1024
	}
	f, err := os.Open(real)
	if err != nil {
		return "", err.Error()
	}
	defer f.Close()
	head := make([]byte, 8192)
	n, _ := io.ReadFull(f, head)
	if isBinary(head[:n]) {
		return fmt.Sprintf("[binary %s %d bytes]", detectMime(head[:n]), fi.Size()), ""
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err.Error()
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return "", err.Error()
	}
	if int64(len(b)) > max {
		s := string(b[:max])
		if off, lim := int(num(a, "offset")), int(num(a, "limit")); off > 0 || lim > 0 {
			return sliceLines(s, off, lim) + "\n...[file truncated]", ""
		}
		return s + "\n...[file truncated]", ""
	}
	s := string(b)
	if off, lim := int(num(a, "offset")), int(num(a, "limit")); off > 0 || lim > 0 {
		return sliceLines(s, off, lim), ""
	}
	return s, ""
}

func sliceLines(s string, offset, limit int) string {
	lines := strings.Split(s, "\n")
	start := 0
	if offset > 1 {
		start = offset - 1
	} else if offset == 1 {
		start = 0
	}
	if start >= len(lines) {
		return ""
	}
	end := len(lines)
	if limit > 0 && start+limit < end {
		end = start + limit
	}
	return strings.Join(lines[start:end], "\n")
}

func isBinary(b []byte) bool {
	for _, c := range b {
		if c == 0 {
			return true
		}
	}
	return false
}

func detectMime(b []byte) string {
	if len(b) == 0 {
		return "application/octet-stream"
	}
	ct := http.DetectContentType(b)
	return strings.Split(ct, ";")[0]
}

func doWrite(ctx context.Context, r Resolver, a map[string]any) (string, string) {
	p := str(a, "path")
	if p == "" {
		return "", "path required"
	}
	real, err := resolveWrite(ctx, r, p)
	if err != nil {
		return "", err.Error()
	}
	if _, err := os.Stat(real); err == nil && !truth(a, "overwrite") {
		return "", "exists: pass overwrite=true"
	}
	if err := os.MkdirAll(filepath.Dir(real), 0755); err != nil {
		return "", err.Error()
	}
	if err := atomicWrite(real, []byte(str(a, "content")), 0644); err != nil {
		return "", err.Error()
	}
	return "wrote " + real, ""
}

func doEdit(ctx context.Context, r Resolver, a map[string]any) (string, string) {
	p := str(a, "path")
	oldS := str(a, "oldString")
	if p == "" || oldS == "" {
		return "", "path and oldString required"
	}
	real, err := resolveWrite(ctx, r, p)
	if err != nil {
		return "", err.Error()
	}
	fi, err := os.Stat(real)
	if err != nil {
		return "", err.Error()
	}
	if mt := num(a, "mtime_ms"); mt > 0 && fi.ModTime().UnixMilli() != mt {
		return "", "conflict: file changed since it was read (mtime mismatch)"
	}
	raw, err := os.ReadFile(real)
	if err != nil {
		return "", err.Error()
	}
	n := strings.Count(string(raw), oldS)
	if n == 0 {
		return "", "oldString not found"
	}
	if n > 1 && !truth(a, "replaceAll") {
		return "", fmt.Sprintf("oldString matches %d times (use replaceAll)", n)
	}
	out := strings.ReplaceAll(string(raw), oldS, str(a, "newString"))
	if err := atomicWrite(real, []byte(out), fi.Mode().Perm()); err != nil {
		return "", err.Error()
	}
	cnt := 1
	if truth(a, "replaceAll") {
		cnt = n
	}
	return fmt.Sprintf("edited %s (%d replacement%s)", real, cnt, plural(cnt)), ""
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".nekomata-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(name, mode)
	return os.Rename(name, path)
}

func doGrep(ctx context.Context, r Resolver, a map[string]any) (string, string) {
	pat := str(a, "pattern")
	if pat == "" {
		return "", "pattern required"
	}
	if truth(a, "literal") {
		pat = regexp.QuoteMeta(pat)
	}
	if !truth(a, "caseSensitive") {
		pat = "(?i)" + pat
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return "", "bad pattern: " + err.Error()
	}
	rootArg := str(a, "path")
	if rootArg == "" {
		rootArg = "."
	}
	real, err := resolvePath(ctx, r, rootArg)
	if err != nil {
		return "", err.Error()
	}
	include := str(a, "include")
	var out []string
	addLine := func(p string, line int, text string) bool {
		out = append(out, fmt.Sprintf("%s:%d:%s", relOrAbs(real, p), line, text))
		return len(out) >= 200
	}
	checkFile := func(p string) bool {
		select {
		case <-ctx.Done():
			return true
		default:
		}
		fi, err := os.Stat(p)
		if err != nil || fi.IsDir() || fi.Size() > 2*1024*1024 {
			return false
		}
		if include != "" {
			ok, _ := path.Match(include, filepath.Base(p))
			if !ok {
				return false
			}
		}
		f, err := os.Open(p)
		if err != nil {
			return false
		}
		defer f.Close()
		buf := make([]byte, 8192)
		n, _ := f.Read(buf)
		if isBinary(buf[:n]) {
			return false
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return false
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if re.MatchString(line) {
				if addLine(p, i+1, line) {
					return true
				}
			}
		}
		return false
	}
	fi, err := os.Stat(real)
	if err != nil {
		return "", err.Error()
	}
	if !fi.IsDir() {
		checkFile(real)
	} else {
		_ = filepath.WalkDir(real, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				name := d.Name()
				if name == ".git" || name == "node_modules" || name == ".gomodcache" || name == ".gocache" {
					return filepath.SkipDir
				}
				return nil
			}
			if checkFile(p) {
				return filepath.SkipAll
			}
			return nil
		})
	}
	return strings.Join(out, "\n"), ""
}

func relOrAbs(root, p string) string {
	if rel, err := filepath.Rel(root, p); err == nil {
		return filepath.ToSlash(rel)
	}
	return p
}

func doGlob(ctx context.Context, r Resolver, a map[string]any) (string, string) {
	pat := str(a, "pattern")
	if pat == "" {
		return "", "pattern required"
	}
	root := str(a, "root")
	if root == "" {
		root = "."
	}
	real, err := resolvePath(ctx, r, root)
	if err != nil {
		return "", err.Error()
	}
	pat = filepath.ToSlash(pat)
	var out []string
	_ = filepath.WalkDir(real, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(real, p)
		if err != nil || rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if matchGlob(pat, rel) {
			out = append(out, filepath.ToSlash(p))
		}
		return nil
	})
	sort.Strings(out)
	if len(out) > 1000 {
		out = append(out[:1000], "...[truncated]")
	}
	return strings.Join(out, "\n"), ""
}

// matchGlob implements doublestar semantics on '/'-separated paths.
func matchGlob(pattern, name string) bool {
	if !strings.Contains(pattern, "**") {
		ok, _ := path.Match(pattern, name)
		return ok
	}
	ps := strings.Split(pattern, "/")
	ns := strings.Split(name, "/")
	return matchSegs(ps, ns)
}

func matchSegs(ps, ns []string) bool {
	if len(ps) == 0 {
		return len(ns) == 0
	}
	if ps[0] == "**" {
		if matchSegs(ps[1:], ns) {
			return true
		}
		if len(ns) > 0 && matchSegs(ps, ns[1:]) {
			return true
		}
		return false
	}
	if len(ns) == 0 {
		return false
	}
	ok, _ := path.Match(ps[0], ns[0])
	if !ok {
		return false
	}
	return matchSegs(ps[1:], ns[1:])
}

func doShell(ctx context.Context, r Resolver, a map[string]any, o BuiltinOptions) (string, string) {
	if o.Runner == nil {
		return "", "shell unavailable: no executor configured"
	}
	cmd := str(a, "command")
	if cmd == "" {
		return "", "command required"
	}
	cwd := str(a, "cwd")
	if cwd != "" {
		real, err := resolvePath(ctx, r, cwd)
		if err != nil {
			return "", err.Error()
		}
		cwd = real
	} else if r != nil {
		if real, err := resolvePath(ctx, r, "."); err == nil {
			cwd = real
		}
	}
	timeout := time.Duration(num(a, "timeout")) * time.Second
	stdout, stderr, code, err := o.Runner.Run(ctx, cmd, cwd, stringList(a["env"]), timeout)
	if err != nil {
		return "", err.Error()
	}
	out := stdout
	if stderr != "" {
		out += "\n[stderr]\n" + stderr
	}
	if code != 0 {
		return "", fmt.Sprintf("exit code %d\n%s", code, out)
	}
	return out, ""
}

func doWebFetch(ctx context.Context, a map[string]any, o BuiltinOptions) (string, string) {
	raw := str(a, "url")
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", "invalid url"
	}
	if !o.AllowPrivateNetwork {
		if err := obs.CheckOutboundHost(ctx, u.Hostname(), false); err != nil {
			return "", err.Error()
		}
	}
	max := int64(num(a, "maxBytes"))
	if max <= 0 || max > 512*1024 {
		max = 512 * 1024
	}
	client := obs.NewSSRFClient(20*time.Second, o.AllowPrivateNetwork)
	if o.HTTP != nil {
		if hc, ok := o.HTTP.(*http.Client); ok && o.AllowPrivateNetwork {
			client = hc
		}
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("too many redirects")
		}
		if !o.AllowPrivateNetwork {
			if err := obs.CheckOutboundHost(req.Context(), req.URL.Hostname(), false); err != nil {
				return err
			}
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return "", err.Error()
	}
	req.Header.Set("User-Agent", "nekomata/0.1")
	resp, err := client.Do(req)
	if err != nil {
		return "", err.Error()
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", fmt.Sprintf("http %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return "", err.Error()
	}
	if int64(len(body)) > max {
		body = body[:max]
	}
	ct := resp.Header.Get("Content-Type")
	if strings.Contains(ct, "html") || strings.Contains(ct, "text/") {
		return htmlToText(string(body)), ""
	}
	return fmt.Sprintf("[binary %s %d bytes]", strings.Split(ct, ";")[0], len(body)), ""
}

func checkPublicHost(ctx context.Context, host string) error {
	return obs.CheckOutboundHost(ctx, host, false)
}

var (
	scriptRe = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>`)
	tagRe    = regexp.MustCompile(`(?s)<[^>]+>`)
	spaceRe  = regexp.MustCompile(`[ \t\r\f]+`)
)

func htmlToText(s string) string {
	s = scriptRe.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, "<br>", "\n")
	s = strings.ReplaceAll(s, "<br/>", "\n")
	s = strings.ReplaceAll(s, "</p>", "\n")
	s = strings.ReplaceAll(s, "</div>", "\n")
	s = tagRe.ReplaceAllString(s, "")
	repl := strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'")
	s = repl.Replace(s)
	s = spaceRe.ReplaceAllString(s, " ")
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func stringList(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
