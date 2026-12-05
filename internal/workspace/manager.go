package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	nex "nekomata/internal/exec"
)

// Workspace is one isolated working directory (opencode worktree analogue).
// ID doubles as the Nekomata project_id so existing thread isolation
// (Thread.ProjectID) works unchanged: default workspace == "default".
type Workspace struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Branch string `json:"branch,omitempty"`
	Base   string `json:"base,omitempty"`
	// Linked marks a workspace added from an existing directory. Removing it
	// only drops the record; the directory and its files stay untouched.
	Linked    bool  `json:"linked,omitempty"`
	CreatedAt int64 `json:"created_at"`
}

var idRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func sanitizeName(name string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		return ""
	}
	// Allow path-ish input ("feature/login") by taking the last segment,
	// then replacing anything outside [A-Za-z0-9_-] with '-'.
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		s = s[i+1:]
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == ' ' || r == '.' || r == '+':
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), "-_")
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

// Manager owns the workspace set for one main project root.
// Persistence is <mainRoot>/.nekomata/workspaces.json; the default workspace
// (id "default", path mainRoot) is always present and cannot be removed.
type Manager struct {
	mainRoot string
	filePath string
	baseDir  string // optional override for new worktree parents; "" = sibling of mainRoot

	mu    sync.Mutex
	items map[string]Workspace
}

func NewManager(mainRoot string) (*Manager, error) {
	abs, err := filepath.Abs(mainRoot)
	if err != nil {
		return nil, err
	}
	m := &Manager{
		mainRoot: abs,
		filePath: filepath.Join(abs, ".nekomata", "workspaces.json"),
		items:    map[string]Workspace{},
	}
	if err := m.load(); err != nil {
		return nil, err
	}
	m.ensureDefaultLocked()
	_ = m.saveLocked()
	return m, nil
}

// SetBaseDir overrides where new worktrees are created (default: sibling of mainRoot).
func (m *Manager) SetBaseDir(dir string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.baseDir = dir
}

func (m *Manager) MainRoot() string { return m.mainRoot }

func (m *Manager) load() error {
	raw, err := os.ReadFile(m.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var rec struct {
		Workspaces []Workspace `json:"workspaces"`
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return err
	}
	for _, w := range rec.Workspaces {
		if w.ID == "" || w.Path == "" {
			continue
		}
		m.items[w.ID] = w
	}
	return nil
}

func (m *Manager) saveLocked() error {
	list := make([]Workspace, 0, len(m.items))
	for _, w := range m.items {
		list = append(list, w)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].ID == "default" {
			return true
		}
		if list[j].ID == "default" {
			return false
		}
		return list[i].CreatedAt < list[j].CreatedAt
	})
	raw, err := json.MarshalIndent(map[string]any{"workspaces": list}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.filePath), 0755); err != nil {
		return err
	}
	tmp := m.filePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, m.filePath)
}

func (m *Manager) ensureDefaultLocked() {
	if _, ok := m.items["default"]; !ok {
		m.items["default"] = Workspace{
			ID: "default", Name: "default", Path: m.mainRoot,
			CreatedAt: time.Now().UTC().UnixMilli(),
		}
		return
	}
	// Keep default pinned to the actual main root (Core may have moved).
	w := m.items["default"]
	w.Path = m.mainRoot
	m.items["default"] = w
}

// List returns default first, then creation order.
func (m *Manager) List() []Workspace {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Workspace, 0, len(m.items))
	for _, w := range m.items {
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ID == "default" {
			return true
		}
		if out[j].ID == "default" {
			return false
		}
		return out[i].CreatedAt < out[j].CreatedAt
	})
	return out
}

// Get returns one workspace by id.
func (m *Manager) Get(id string) (Workspace, error) {
	if id == "" {
		id = "default"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.items[id]
	if !ok {
		return Workspace{}, fmt.Errorf("workspace not found: %s", id)
	}
	return w, nil
}

// PathFor resolves the absolute path for id ("" == default).
func (m *Manager) PathFor(id string) (string, error) {
	w, err := m.Get(id)
	if err != nil {
		return "", err
	}
	return w.Path, nil
}

// PathForOrDefault never fails: unknown ids fall back to main root.
func (m *Manager) PathForOrDefault(id string) string {
	if p, err := m.PathFor(id); err == nil {
		return p
	}
	return m.mainRoot
}

// Add registers an existing directory as a workspace ("add project").
// Unlike Create it does not create, copy or move anything on disk; Remove
// only drops the record so the user's directory is never deleted.
func (m *Manager) Add(name, dir string) (Workspace, error) {
	raw := strings.TrimSpace(dir)
	if raw == "" {
		return Workspace{}, fmt.Errorf("workspace path is required")
	}
	raw = expandHome(raw)
	if !filepath.IsAbs(raw) {
		raw = filepath.Join(m.mainRoot, raw)
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return Workspace{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return Workspace{}, fmt.Errorf("workspace path: %w", err)
	}
	if !info.IsDir() {
		return Workspace{}, fmt.Errorf("workspace path is not a directory: %s", abs)
	}
	if reason := rejectDangerousWorkspaceDir(abs); reason != "" {
		return Workspace{}, fmt.Errorf("workspace path rejected: %s (%s)", abs, reason)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = filepath.Base(abs)
	}
	id := sanitizeName(name)
	if id == "" {
		// Display names may be non-ASCII; derive the on-disk identity from
		// the directory base, then fall back to a stable generic id.
		id = sanitizeName(filepath.Base(abs))
	}
	if id == "" {
		id = "workspace"
	}
	if !idRe.MatchString(id) {
		return Workspace{}, fmt.Errorf("invalid workspace name %q", name)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.items {
		if sameDir(w.Path, abs) {
			return Workspace{}, fmt.Errorf("directory already added as workspace %q", w.ID)
		}
	}
	origID := id
	for i := 2; ; i++ {
		if _, ok := m.items[id]; !ok {
			break
		}
		id = fmt.Sprintf("%s-%d", origID, i)
		if i > 999 {
			return Workspace{}, fmt.Errorf("workspace name exhausted")
		}
	}
	w := Workspace{
		ID: id, Name: name, Path: abs, Linked: true,
		CreatedAt: time.Now().UTC().UnixMilli(),
	}
	m.items[id] = w
	if err := m.saveLocked(); err != nil {
		delete(m.items, id)
		return Workspace{}, err
	}
	return w, nil
}

// rejectDangerousWorkspaceDir reports why abs must not become a workspace.
// Roots (C:\, /) and the user's home directory would make every snapshot
// scan walk hundreds of thousands of files and block the single NMP
// connection for minutes (frozen sidebar + spinning settings page).
func rejectDangerousWorkspaceDir(abs string) string {
	clean := filepath.Clean(abs)
	if filepath.Dir(clean) == clean {
		return "a filesystem root would make snapshots scan the whole disk"
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if sameDir(clean, filepath.Clean(home)) {
			return "your home directory would make snapshots scan every app cache"
		}
	}
	return ""
}

// sameDir reports whether two paths name the same directory (handles Windows
// case/8.3 aliases via os.SameFile when both exist).
func sameDir(a, b string) bool {
	ai, errA := os.Stat(a)
	bi, errB := os.Stat(b)
	if errA == nil && errB == nil {
		return os.SameFile(ai, bi)
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// expandHome accepts "~", "~/dir" and `~\dir` for UI/CLI convenience.
func expandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, `~\`) {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	return filepath.Join(home, p[2:])
}

// Create provisions a new isolated directory (opencode worktree_create).
// name is human input ("login"); id is derived and uniquified.
// branch/base are git-scoped: branch empty => detached HEAD at base (default HEAD).
func (m *Manager) Create(name, branch, base string) (Workspace, error) {
	id := sanitizeName(name)
	if id == "" {
		return Workspace{}, fmt.Errorf("invalid workspace name %q: use [A-Za-z0-9_.-]+", name)
	}
	if !idRe.MatchString(id) {
		return Workspace{}, fmt.Errorf("invalid workspace name %q", name)
	}
	branch = strings.TrimSpace(branch)
	base = strings.TrimSpace(base)
	if branch != "" && !idRe.MatchString(strings.ReplaceAll(branch, "/", "-")) {
		// Branches may contain '/'; validate loosely.
		if strings.Contains(branch, "..") || strings.ContainsAny(branch, " ~^:?*[]\\") {
			return Workspace{}, fmt.Errorf("invalid branch %q", branch)
		}
	}

	m.mu.Lock()
	origID := id
	for i := 2; ; i++ {
		if _, ok := m.items[id]; !ok {
			break
		}
		id = fmt.Sprintf("%s-%d", origID, i)
		if i > 999 {
			m.mu.Unlock()
			return Workspace{}, fmt.Errorf("workspace name exhausted")
		}
	}
	target := m.targetPathLocked(id)
	m.mu.Unlock()

	if err := m.provision(target, branch, base); err != nil {
		return Workspace{}, err
	}
	w := Workspace{
		ID: id, Name: strings.TrimSpace(name), Path: target,
		Branch: branch, Base: base, CreatedAt: time.Now().UTC().UnixMilli(),
	}
	if w.Name == "" {
		w.Name = id
	}
	m.mu.Lock()
	m.items[id] = w
	_ = m.saveLocked()
	m.mu.Unlock()
	return w, nil
}

func (m *Manager) targetPathLocked(id string) string {
	base := m.baseDir
	if base == "" {
		base = filepath.Dir(m.mainRoot)
	}
	rootBase := filepath.Base(m.mainRoot)
	if rootBase == "" || rootBase == "." || rootBase == "/" {
		rootBase = "project"
	}
	return filepath.Join(base, rootBase+"--"+id)
}

// Remove deletes the worktree record and its directory (opencode worktree_remove).
// force discards uncommitted changes (git worktree remove --force).
func (m *Manager) Remove(id string, force bool) error {
	if id == "" || id == "default" {
		return fmt.Errorf("cannot remove the default workspace")
	}
	m.mu.Lock()
	w, ok := m.items[id]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("workspace not found: %s", id)
	}
	if w.Linked {
		// Added directories are owned by the user: unregister only.
		m.mu.Lock()
		delete(m.items, id)
		_ = m.saveLocked()
		m.mu.Unlock()
		return nil
	}
	if err := m.unprovision(w.Path, force); err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.items, id)
	_ = m.saveLocked()
	m.mu.Unlock()
	return nil
}

func (m *Manager) provision(target, branch, base string) error {
	if _, err := os.Stat(target); err == nil {
		return fmt.Errorf("target exists: %s", target)
	}
	if isGitRepo(m.mainRoot) {
		ref := base
		if ref == "" {
			ref = "HEAD"
		}
		var args []string
		if branch != "" {
			args = []string{"worktree", "add", "-B", branch, target, ref}
		} else {
			args = []string{"worktree", "add", "--detach", target, ref}
		}
		if out, err := runGit(m.mainRoot, args...); err != nil {
			return fmt.Errorf("git worktree add: %v: %s", err, out)
		}
		return nil
	}
	return os.MkdirAll(target, 0755)
}

func (m *Manager) unprovision(target string, force bool) error {
	if isGitRepo(m.mainRoot) {
		args := []string{"worktree", "remove", target}
		if force {
			args = []string{"worktree", "remove", "--force", target}
		}
		if out, err := runGit(m.mainRoot, args...); err != nil {
			if !force {
				return fmt.Errorf("git worktree remove: %v: %s (retry with force)", err, out)
			}
			// Force fallback: drop the admin entry then delete files.
			_, _ = runGit(m.mainRoot, "worktree", "remove", "--force", target)
		}
		_, _ = runGit(m.mainRoot, "worktree", "prune")
		_ = os.RemoveAll(target)
		return nil
	}
	return os.RemoveAll(target)
}

func isGitRepo(dir string) bool {
	// Worktrees carry a .git file; the main checkout carries .git/ or a file.
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return true
	}
	// Bare check via git itself (covers odd layouts).
	cmd := exec.Command("git", "rev-parse", "--git-dir")
	cmd.Dir = dir
	nex.HideWindow(cmd)
	if err := cmd.Run(); err == nil {
		return true
	}
	return false
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	nex.HideWindow(cmd)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// ---- context plumbing (per-turn workspace binding) ----

type ctxKey struct{}

func WithWorkspaceID(ctx context.Context, id string) context.Context {
	if id == "" {
		id = "default"
	}
	return context.WithValue(ctx, ctxKey{}, id)
}

func WorkspaceIDFrom(ctx context.Context) string {
	if ctx == nil {
		return "default"
	}
	if v, ok := ctx.Value(ctxKey{}).(string); ok && v != "" {
		return v
	}
	return "default"
}
