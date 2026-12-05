package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// WorkspaceSession constrains all file/tool IO to roots (Plan 13 S1).
// It lives in sandbox (zero internal dependencies) so workspace routing and
// exec/tool callers share one guard without workspace -> exec coupling.
type WorkspaceSession struct {
	Roots         []string
	ReadOnlyRoots []string
	DenyList      []string
}

// Resolve normalizes p and enforces roots/deny (M1: prefix + symlink + ADS + proc checks).
func (w WorkspaceSession) Resolve(p string) (string, error) {
	if strings.Contains(p, ":") && len(p) > 2 && p[1] != ':' {
		return "", fmt.Errorf("scope: ADS stream denied")
	}
	if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//proc/self/root") || p == "/proc/self/root" || strings.Contains(p, "../proc/self/root") {
		return "", fmt.Errorf("scope: escape denied")
	}
	abs := p
	if !filepath.IsAbs(p) {
		base := "."
		if len(w.Roots) > 0 {
			base = w.Roots[0]
		}
		abs = filepath.Join(base, p)
	}
	abs = filepath.Clean(abs)
	// parent-dir symlink resolution (new-file fallback)
	dir := abs
	if _, err := os.Lstat(abs); os.IsNotExist(err) {
		dir = filepath.Dir(abs)
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		if dir == abs {
			abs = real
		} else {
			abs = filepath.Join(real, filepath.Base(abs))
		}
	}
	// Final component may itself be a symlink pointing outside the roots.
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	lower := strings.ToLower(abs)
	for _, d := range w.DenyList {
		dl := strings.ToLower(filepath.Clean(d))
		if lower == dl || strings.HasPrefix(lower, dl+string(os.PathSeparator)) {
			return "", fmt.Errorf("scope: denied path")
		}
		if strings.Contains(d, ".ssh") && strings.Contains(lower, ".ssh") {
			return "", fmt.Errorf("scope: denied path")
		}
	}
	// Re-check deny list after full symlink resolution.
	for _, d := range w.DenyList {
		dl := strings.ToLower(filepath.Clean(d))
		if lower == dl || strings.HasPrefix(lower, dl+string(os.PathSeparator)) {
			return "", fmt.Errorf("scope: denied path")
		}
	}
	// must be under roots or read-only roots
	ok := false
	for _, r := range append(append([]string{}, w.Roots...), w.ReadOnlyRoots...) {
		rl := strings.ToLower(filepath.Clean(r))
		if lower == rl || strings.HasPrefix(lower, rl+string(os.PathSeparator)) {
			ok = true
			break
		}
	}
	if !ok {
		return "", fmt.Errorf("scope: outside workspace")
	}
	return abs, nil
}

// ResolveForWrite is Resolve plus a read-only guard: paths under
// ReadOnlyRoots (e.g. skill roots) are rejected for writes. Reads keep
// using Resolve. Read-only wins over Roots (deny by default).
func (w WorkspaceSession) ResolveForWrite(p string) (string, error) {
	abs, err := w.Resolve(p)
	if err != nil {
		return "", err
	}
	lower := strings.ToLower(abs)
	for _, r := range w.ReadOnlyRoots {
		rl := strings.ToLower(filepath.Clean(r))
		if lower == rl || strings.HasPrefix(lower, rl+string(os.PathSeparator)) {
			return "", fmt.Errorf("scope: read-only path")
		}
	}
	return abs, nil
}
