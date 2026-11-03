package tool

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type Annotations struct {
	ReadOnly bool
	Destructive bool
	Idempotent bool
	OpenWorld bool
}

type Spec struct {
	Name string
	Description string
	Schema string
	Annotations Annotations
}

type Resolver interface {
	Resolve(p string) (string, error)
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

func NewBuiltin(r Resolver) *StaticRegistry {
	tools := []Tool{
		{Name: "read", Description: "read file or directory", ReadOnly: true},
		{Name: "grep", Description: "search text", ReadOnly: true},
		{Name: "glob", Description: "find files by pattern", ReadOnly: true},
		{Name: "write", Description: "create or overwrite file"},
		{Name: "edit", Description: "precise patch: oldString must match uniquely"},
		{Name: "shell", Description: "run command in sandbox", OpenWorld: true},
	}
	return NewStatic(tools, func(ctx context.Context, c Call) (Result, error) {
		t0 := time.Now()
		text, errText := dispatch(ctx, r, c)
		lat := time.Since(t0).Milliseconds()
		if errText != "" {
			return Result{CallID: c.CallID, Name: c.Name, OK: false, Text: "", Error: errText, LatencyMs: lat}, nil
		}
		if t, trunc := Truncate(text); trunc {
			return Result{CallID: c.CallID, Name: c.Name, OK: true, Text: t, LatencyMs: lat}, nil
		}
		return Result{CallID: c.CallID, Name: c.Name, OK: true, Text: text, LatencyMs: lat}, nil
	})
}

func args(c Call) map[string]any {
	var m map[string]any
	_ = json.Unmarshal([]byte(c.ArgsJSON), &m)
	if m == nil {
		m = map[string]any{}
	}
	return m
}

func dispatch(ctx context.Context, r Resolver, c Call) (string, string) {
	a := args(c)
	switch c.Name {
	case "read":
		p, _ := a["path"].(string)
		real, err := r.Resolve(p)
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
			var names []string
			for i, e := range ents {
				if i >= 200 {
					names = append(names, "...[truncated]")
					break
				}
				names = append(names, e.Name())
			}
			sort.Strings(names)
			return strings.Join(names, "\n"), ""
		}
		b, err := os.ReadFile(real)
		if err != nil {
			return "", err.Error()
		}
		return string(b), ""
	case "glob":
		pat, _ := a["pattern"].(string)
		root, _ := a["root"].(string)
		if root == "" && r != nil {
			if ws, err := r.Resolve("."); err == nil {
				root = ws
			}
		}
		matches, err := globWalk(root, pat)
		if err != nil {
			return "", err.Error()
		}
		if len(matches) > 1000 {
			matches = matches[:1000]
		}
		return strings.Join(matches, "\n"), ""
	case "grep":
		pat, _ := a["pattern"].(string)
		path, _ := a["path"].(string)
		if path == "" {
			path = "."
		}
		real, err := r.Resolve(path)
		if err != nil {
			return "", err.Error()
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			return "", "bad pattern: " + err.Error()
		}
		var out []string
		_ = filepath.Walk(real, func(p string, fi os.FileInfo, err error) error {
			if err != nil || fi.IsDir() || len(out) >= 200 {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			for i, line := range strings.Split(string(b), "\n") {
				if re.MatchString(line) {
					out = append(out, fmt.Sprintf("%s:%d:%s", p, i+1, line))
					if len(out) >= 200 {
						break
					}
				}
			}
			return nil
		})
		return strings.Join(out, "\n"), ""
	case "write":
		p, _ := a["path"].(string)
		content, _ := a["content"].(string)
		real, err := r.Resolve(p)
		if err != nil {
			return "", err.Error()
		}
		if _, err := os.Stat(real); err == nil {
			if ov, _ := a["overwrite"].(bool); !ov {
				return "", "exists: pass overwrite=true"
			}
		}
		_ = os.MkdirAll(filepath.Dir(real), 0755)
		if err := os.WriteFile(real, []byte(content), 0644); err != nil {
			return "", err.Error()
		}
		return "wrote " + real, ""
	case "edit":
		p, _ := a["path"].(string)
		oldS, _ := a["oldString"].(string)
		newS, _ := a["newString"].(string)
		real, err := r.Resolve(p)
		if err != nil {
			return "", err.Error()
		}
		b, err := os.ReadFile(real)
		if err != nil {
			return "", err.Error()
		}
		n := strings.Count(string(b), oldS)
		if n == 0 {
			return "", "oldString not found"
		}
		replaceAll, _ := a["replaceAll"].(bool)
		if n > 1 && !replaceAll {
			return "", fmt.Sprintf("oldString matches %d times (use replaceAll)", n)
		}
		out := strings.ReplaceAll(string(b), oldS, newS)
		tmp := real + ".tmp"
		if err := os.WriteFile(tmp, []byte(out), 0644); err != nil {
			return "", err.Error()
		}
		if err := os.Rename(tmp, real); err != nil {
			if werr := os.WriteFile(real, []byte(out), 0644); werr != nil {
				return "", werr.Error()
			}
			_ = os.Remove(tmp)
		}
		return "edited " + real, ""
	case "shell":
		return "", "shell disabled in M1 sandbox (use executor in M2)"
	}
	return "", "unknown tool: " + c.Name
}

func globWalk(root, pat string) ([]string, error) {
	var out []string
	err := filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		ok, _ := filepath.Match(pat, rel)
		if ok || rel == pat {
			out = append(out, p)
			return nil
		}
		if strings.Contains(pat, "**") {
			suffix := strings.ReplaceAll(pat, "**/", "")
			suffix = strings.ReplaceAll(suffix, "**", "")
			if strings.HasSuffix(rel, strings.TrimPrefix(suffix, "/")) {
				out = append(out, p)
			}
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}
