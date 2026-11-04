package exec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FuzzResolve (Plan 17 §5: path fuzz): hostile path spellings must either be
// rejected or resolve inside the workspace roots — never panic and never
// escape. Symlink races are out of scope (single Turn snapshot semantics);
// resolution itself must be total.
func FuzzResolve(f *testing.F) {
	seeds := []string{
		"",
		".",
		"a.txt",
		"..",
		"../..",
		"a/../../..",
		"/abs/path",
		`C:\Windows\System32`,
		`\\unc\share`,
		"a:b",
		"com1",
		"a/./b/../c",
		".ssh/id_rsa",
		"/proc/self/root",
		"....//....",
		"a\u0000b",
		"\u202e reversed",
		strings.Repeat("a/", 200) + "x",
		strings.Repeat("../", 50) + "etc/passwd",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, p string) {
		root := t.TempDir()
		if real, err := filepath.EvalSymlinks(root); err == nil {
			root = real
		}
		if err := os.MkdirAll(filepath.Join(root, "sub"), 0755); err != nil {
			t.Skip("no temp dir")
		}
		w := WorkspaceSession{Roots: []string{root}}
		abs, err := w.Resolve(p)
		if err != nil {
			return
		}
		rl := strings.ToLower(filepath.Clean(root))
		al := strings.ToLower(filepath.Clean(abs))
		if al != rl && !strings.HasPrefix(al, rl+string(os.PathSeparator)) {
			t.Fatalf("escape: %q resolved to %q outside %q", p, abs, root)
		}
	})
}
