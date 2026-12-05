package snapshot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// MaxTrackFileBytes skips huge binary blobs (e.g. VM images, large archives).
	MaxTrackFileBytes int64 = 16 * 1024 * 1024

	// MaxScanFiles / MaxScanBytes bound a single working-tree scan so a
	// workspace rooted at a huge directory (disk root, home, unignored
	// monorepo) fails fast with a clear error instead of blocking the
	// single NMP connection for minutes (frozen sidebar + spinning
	// settings page). Warm scans usually stay far below both budgets
	// thanks to the stat cache.
	MaxScanFiles = 60000
	MaxScanBytes int64 = 1024 * 1024 * 1024

	// Special snapshot IDs accepted by Get, Diff, and Rollback.
	RefBaseline = "baseline"
	RefLatest   = "latest"
	RefWorking  = "working"
)

// CaptureOpts configures a workspace snapshot capture.
type CaptureOpts struct {
	Label    string
	Kind     string // baseline | checkpoint | pre_turn | post_turn | pre_rollback
	ThreadID string
	TurnID   string
}

// DiffOpts configures comparison between two workspace states.
type DiffOpts struct {
	Paths        []string
	ContextLines int
	SkipContent  bool // only compute changed file paths/statuses, skipping object reads and line diffs
}

// DiffResult summarizes all file changes between FromID and ToID.
type DiffResult struct {
	Engine    string     `json:"engine"`
	FromID    string     `json:"from_id"`
	ToID      string     `json:"to_id"`
	Branch    string     `json:"branch"`
	Files     []FileDiff `json:"files"`
	Additions int        `json:"additions"`
	Deletions int        `json:"deletions"`
}

// RollbackResult reports what was restored or deleted during a rollback.
type RollbackResult struct {
	TargetID         string   `json:"target_id"`
	SafetySnapshotID string   `json:"safety_snapshot_id"`
	Restored         []string `json:"restored"`
	Deleted          []string `json:"deleted"`
	Unchanged        int      `json:"unchanged"`
}

// Engine provides lightweight, git-free content-addressed snapshots, fast
// Myers diffs, and safe rollback for a single Nekomata workspace root.
type Engine struct {
	root     string
	storeDir string
	mu       sync.Mutex
}

// NewEngine creates a snapshot/diff engine for workspaceRoot.
// If storeDir is empty, defaults to <workspaceRoot>/.nekomata/snapshots.
func NewEngine(workspaceRoot, storeDir string) (*Engine, error) {
	if strings.TrimSpace(workspaceRoot) == "" {
		return nil, errors.New("workspace root is required")
	}
	absRoot, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(storeDir) == "" {
		storeDir = filepath.Join(absRoot, ".nekomata", "snapshots")
	} else {
		storeDir, err = filepath.Abs(storeDir)
		if err != nil {
			return nil, err
		}
	}
	return &Engine{root: absRoot, storeDir: storeDir}, nil
}

func (e *Engine) Root() string     { return e.root }
func (e *Engine) StoreDir() string { return e.storeDir }

// EnsureBaseline initializes a baseline snapshot if none exists yet.
func (e *Engine) EnsureBaseline(ctx context.Context) (SnapshotMeta, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	idx, err := e.loadIndexLocked()
	if err != nil {
		return SnapshotMeta{}, err
	}
	if idx.BaselineID != "" {
		for _, m := range idx.Snapshots {
			if m.ID == idx.BaselineID {
				return m, nil
			}
		}
	}
	return e.captureLocked(ctx, &idx, CaptureOpts{
		Label: "initial baseline",
		Kind:  "baseline",
	}, true)
}

// ResetBaseline captures the current workspace state and marks it as the new baseline.
func (e *Engine) ResetBaseline(ctx context.Context) (SnapshotMeta, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	idx, err := e.loadIndexLocked()
	if err != nil {
		return SnapshotMeta{}, err
	}
	return e.captureLocked(ctx, &idx, CaptureOpts{
		Label: "baseline reset",
		Kind:  "baseline",
	}, true)
}

// Capture records a point-in-time snapshot of the workspace.
func (e *Engine) Capture(ctx context.Context, opts CaptureOpts) (SnapshotMeta, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	idx, err := e.loadIndexLocked()
	if err != nil {
		return SnapshotMeta{}, err
	}
	if opts.Kind == "" {
		opts.Kind = "checkpoint"
	}
	setBaseline := idx.BaselineID == "" || opts.Kind == "baseline"
	return e.captureLocked(ctx, &idx, opts, setBaseline)
}

func (e *Engine) captureLocked(ctx context.Context, idx *snapshotIndex, opts CaptureOpts, setBaseline bool) (SnapshotMeta, error) {
	entries, totalBytes, err := e.scanWorking(ctx, idx.StatCache, true, nil, nil)
	if err != nil {
		return SnapshotMeta{}, err
	}

	parentID := ""
	if n := len(idx.Snapshots); n > 0 {
		parentID = idx.Snapshots[n-1].ID
	}
	meta := SnapshotMeta{
		ID:         newSnapshotID(),
		ParentID:   parentID,
		ThreadID:   opts.ThreadID,
		TurnID:     opts.TurnID,
		Label:      opts.Label,
		Kind:       opts.Kind,
		CreatedAt:  time.Now().UTC().UnixMilli(),
		FileCount:  len(entries),
		TotalBytes: totalBytes,
	}
	snap := Snapshot{Meta: meta, Files: entries}
	if err := e.saveManifestLocked(snap); err != nil {
		return SnapshotMeta{}, err
	}

	// Refresh stat cache for current files.
	newCache := make(map[string]statCacheEntry, len(entries))
	for _, f := range entries {
		newCache[f.Path] = statCacheEntry{
			Size:      f.Size,
			ModTimeNS: f.ModTimeNS,
			SHA256:    f.SHA256,
		}
	}
	idx.StatCache = newCache
	idx.Snapshots = append(idx.Snapshots, meta)
	if setBaseline {
		idx.BaselineID = meta.ID
	}
	if err := e.saveIndexLocked(*idx); err != nil {
		return SnapshotMeta{}, err
	}
	return meta, nil
}

// List returns snapshots newest-first, optionally filtered by threadID.
func (e *Engine) List(threadID string, limit int) ([]SnapshotMeta, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	idx, err := e.loadIndexLocked()
	if err != nil {
		return nil, err
	}
	out := make([]SnapshotMeta, 0, len(idx.Snapshots))
	for i := len(idx.Snapshots) - 1; i >= 0; i-- {
		m := idx.Snapshots[i]
		if threadID != "" && m.ThreadID != threadID {
			continue
		}
		out = append(out, m)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// BaselineID returns the current baseline snapshot ID (empty if uninitialized).
func (e *Engine) BaselineID() (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	idx, err := e.loadIndexLocked()
	if err != nil {
		return "", err
	}
	return idx.BaselineID, nil
}

// FirstForThread returns the earliest snapshot recorded for threadID, if any.
func (e *Engine) FirstForThread(threadID string) (SnapshotMeta, bool, error) {
	if strings.TrimSpace(threadID) == "" {
		return SnapshotMeta{}, false, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	idx, err := e.loadIndexLocked()
	if err != nil {
		return SnapshotMeta{}, false, err
	}
	for _, m := range idx.Snapshots {
		if m.ThreadID == threadID {
			return m, true, nil
		}
	}
	return SnapshotMeta{}, false, nil
}

// Get loads a snapshot by ID, or "baseline" / "latest".
func (e *Engine) Get(id string) (Snapshot, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	idx, err := e.loadIndexLocked()
	if err != nil {
		return Snapshot{}, err
	}
	resolved, err := resolveSnapshotIDLocked(idx, id)
	if err != nil {
		return Snapshot{}, err
	}
	return e.loadManifestLocked(resolved)
}

func resolveSnapshotIDLocked(idx snapshotIndex, id string) (string, error) {
	switch id {
	case "", RefBaseline:
		if idx.BaselineID == "" {
			return "", errors.New("no baseline snapshot exists")
		}
		return idx.BaselineID, nil
	case RefLatest:
		if len(idx.Snapshots) == 0 {
			return "", errors.New("no snapshots exist")
		}
		return idx.Snapshots[len(idx.Snapshots)-1].ID, nil
	default:
		for _, m := range idx.Snapshots {
			if m.ID == id {
				return id, nil
			}
		}
		return "", fmt.Errorf("snapshot not found: %s", id)
	}
}

// Diff compares two snapshots, or a snapshot (fromID) against the live working
// directory (toID == "" or "working").
func (e *Engine) Diff(ctx context.Context, fromID, toID string, opts DiffOpts) (DiffResult, error) {
	if fromID == "" {
		fromID = RefBaseline
	}
	if toID == "" {
		toID = RefWorking
	}
	ctxLines := opts.ContextLines
	if ctxLines <= 0 {
		ctxLines = DefaultContextLines
	}

	e.mu.Lock()
	idx, err := e.loadIndexLocked()
	if err != nil {
		e.mu.Unlock()
		return DiffResult{}, err
	}
	resolvedFrom, err := resolveSnapshotIDLocked(idx, fromID)
	if err != nil {
		e.mu.Unlock()
		return DiffResult{}, err
	}
	fromSnap, err := e.loadManifestLocked(resolvedFrom)
	if err != nil {
		e.mu.Unlock()
		return DiffResult{}, err
	}

	var toSnap Snapshot
	var resolvedTo string
	var quickCache map[string]statCacheEntry
	liveWorking := toID == RefWorking
	if liveWorking {
		quickCache = make(map[string]statCacheEntry, len(fromSnap.Files)+len(idx.StatCache))
		for _, f := range fromSnap.Files {
			quickCache[f.Path] = statCacheEntry{
				Size:      f.Size,
				ModTimeNS: f.ModTimeNS,
				SHA256:    f.SHA256,
			}
		}
		for p, c := range idx.StatCache {
			quickCache[p] = c
		}
	} else {
		resolvedTo, err = resolveSnapshotIDLocked(idx, toID)
		if err != nil {
			e.mu.Unlock()
			return DiffResult{}, err
		}
		toSnap, err = e.loadManifestLocked(resolvedTo)
		if err != nil {
			e.mu.Unlock()
			return DiffResult{}, err
		}
	}
	e.mu.Unlock()

	fromMap := make(map[string]FileEntry, len(fromSnap.Files))
	for _, f := range fromSnap.Files {
		fromMap[f.Path] = f
	}

	pathFilter := makePathFilter(opts.Paths)

	var toEntries []FileEntry
	var keptBytes map[string][]byte
	if liveWorking {
		resolvedTo = RefWorking
		var wantBytes func(relSlash, sum string) bool
		if !opts.SkipContent {
			keptBytes = make(map[string][]byte)
			wantBytes = func(relSlash, sum string) bool {
				fromE, ok := fromMap[relSlash]
				return !ok || fromE.SHA256 != sum
			}
		}
		if pathFilter != nil {
			toEntries, keptBytes, err = e.scanWorkingPaths(ctx, pathFilter, quickCache, wantBytes)
		} else {
			toEntries, _, err = e.scanWorking(ctx, quickCache, false, keptBytes, wantBytes)
		}
		if err != nil {
			return DiffResult{}, err
		}
	} else {
		toEntries = toSnap.Files
	}

	toMap := make(map[string]FileEntry, len(toEntries))
	for _, f := range toEntries {
		toMap[f.Path] = f
	}

	// Identify added, deleted, modified.
	var addedPaths, deletedPaths, modifiedPaths []string
	for p, toE := range toMap {
		if pathFilter != nil && !pathFilter[p] {
			continue
		}
		fromE, ok := fromMap[p]
		if !ok {
			addedPaths = append(addedPaths, p)
		} else if fromE.SHA256 != toE.SHA256 {
			modifiedPaths = append(modifiedPaths, p)
		}
	}
	for p := range fromMap {
		if pathFilter != nil && !pathFilter[p] {
			continue
		}
		if _, ok := toMap[p]; !ok {
			deletedPaths = append(deletedPaths, p)
		}
	}
	sort.Strings(addedPaths)
	sort.Strings(deletedPaths)
	sort.Strings(modifiedPaths)

	// Detect pure renames (deleted + added with identical SHA-256).
	deletedByHash := make(map[string][]string)
	for _, p := range deletedPaths {
		h := fromMap[p].SHA256
		deletedByHash[h] = append(deletedByHash[h], p)
	}
	renamedOld := make(map[string]bool)
	renamedNew := make(map[string]string) // newPath -> oldPath
	for _, np := range addedPaths {
		h := toMap[np].SHA256
		if cands := deletedByHash[h]; len(cands) > 0 {
			op := cands[0]
			deletedByHash[h] = cands[1:]
			renamedOld[op] = true
			renamedNew[np] = op
		}
	}

	readTargetBytes := func(relPath string) ([]byte, error) {
		if liveWorking {
			if b, ok := keptBytes[relPath]; ok {
				return b, nil
			}
			return os.ReadFile(filepath.Join(e.root, filepath.FromSlash(relPath)))
		}
		return e.getObject(toMap[relPath].SHA256)
	}

	type diffTask struct {
		status  DiffStatus
		oldPath string
		newPath string
	}
	var tasks []diffTask
	var files []FileDiff
	totalAdd, totalDel := 0, 0

	if opts.SkipContent {
		for _, p := range modifiedPaths {
			files = append(files, FileDiff{Path: p, Status: StatusModified})
		}
		for _, p := range addedPaths {
			if oldP, isRename := renamedNew[p]; isRename {
				files = append(files, FileDiff{Path: p, OldPath: oldP, Status: StatusRenamed})
			} else {
				files = append(files, FileDiff{Path: p, Status: StatusAdded})
			}
		}
		for _, p := range deletedPaths {
			if renamedOld[p] {
				continue
			}
			files = append(files, FileDiff{Path: p, Status: StatusDeleted})
		}
	} else {
		for _, p := range modifiedPaths {
			tasks = append(tasks, diffTask{status: StatusModified, oldPath: p, newPath: p})
		}
		for _, p := range addedPaths {
			if oldP, isRename := renamedNew[p]; isRename {
				files = append(files, FileDiff{
					Path:    p,
					OldPath: oldP,
					Status:  StatusRenamed,
					Diff:    fmt.Sprintf("diff --git a/%s b/%s\nrename from %s\nrename to %s", oldP, p, oldP, p),
				})
				continue
			}
			tasks = append(tasks, diffTask{status: StatusAdded, newPath: p})
		}
		for _, p := range deletedPaths {
			if renamedOld[p] {
				continue
			}
			tasks = append(tasks, diffTask{status: StatusDeleted, oldPath: p})
		}

		if len(tasks) > 0 {
			results := make([]FileDiff, len(tasks))
			runTask := func(t diffTask) (FileDiff, error) {
				var oldBytes, newBytes []byte
				var err error
				if t.status == StatusModified || t.status == StatusDeleted {
					oldBytes, err = e.getObject(fromMap[t.oldPath].SHA256)
					if err != nil {
						return FileDiff{}, err
					}
				}
				if t.status == StatusModified || t.status == StatusAdded {
					newBytes, err = readTargetBytes(t.newPath)
					if err != nil {
						return FileDiff{}, err
					}
				}
				return ComputeFileDiff(t.oldPath, t.newPath, t.status, oldBytes, newBytes, ctxLines), nil
			}

			workers := runtime.GOMAXPROCS(0)
			if workers > 8 {
				workers = 8
			}
			if workers > len(tasks) {
				workers = len(tasks)
			}
			if workers <= 1 {
				for i, t := range tasks {
					fd, err := runTask(t)
					if err != nil {
						return DiffResult{}, err
					}
					results[i] = fd
				}
			} else {
				var nextIdx int
				var idxMu sync.Mutex
				var firstErr error
				var errMu sync.Mutex
				var wg sync.WaitGroup
				wg.Add(workers)
				for w := 0; w < workers; w++ {
					go func() {
						defer wg.Done()
						for {
							idxMu.Lock()
							i := nextIdx
							nextIdx++
							idxMu.Unlock()
							if i >= len(tasks) {
								return
							}
							errMu.Lock()
							hasErr := firstErr != nil
							errMu.Unlock()
							if hasErr {
								return
							}
							fd, err := runTask(tasks[i])
							if err != nil {
								errMu.Lock()
								if firstErr == nil {
									firstErr = err
								}
								errMu.Unlock()
								return
							}
							results[i] = fd
						}
					}()
				}
				wg.Wait()
				if firstErr != nil {
					return DiffResult{}, firstErr
				}
			}

			for _, fd := range results {
				totalAdd += fd.Additions
				totalDel += fd.Deletions
				files = append(files, fd)
			}
		}
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].Path < files[j].Path
	})

	if files == nil {
		files = []FileDiff{}
	}

	return DiffResult{
		Engine:    "nekomata",
		FromID:    resolvedFrom,
		ToID:      resolvedTo,
		Branch:    ReadBranchHint(e.root),
		Files:     files,
		Additions: totalAdd,
		Deletions: totalDel,
	}, nil
}

// Rollback restores the entire workspace (or specific paths) to targetID.
// A safety "pre_rollback" snapshot is captured automatically before any file
// on disk is modified.
func (e *Engine) Rollback(ctx context.Context, targetID string, paths []string) (RollbackResult, error) {
	if targetID == "" {
		targetID = RefBaseline
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	idx, err := e.loadIndexLocked()
	if err != nil {
		return RollbackResult{}, err
	}
	resolvedTarget, err := resolveSnapshotIDLocked(idx, targetID)
	if err != nil {
		return RollbackResult{}, err
	}
	targetSnap, err := e.loadManifestLocked(resolvedTarget)
	if err != nil {
		return RollbackResult{}, err
	}

	// Validate requested paths first.
	var filter map[string]bool
	if len(paths) > 0 {
		filter = make(map[string]bool, len(paths))
		for _, raw := range paths {
			clean := filepath.ToSlash(filepath.Clean(raw))
			if clean == "." || clean == "" || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") || filepath.IsAbs(raw) {
				return RollbackResult{}, fmt.Errorf("invalid rollback path: %q", raw)
			}
			filter[clean] = true
		}
	}

	// Capture safety snapshot before touching disk.
	safetyMeta, err := e.captureLocked(ctx, &idx, CaptureOpts{
		Label: "before rollback to " + resolvedTarget,
		Kind:  "pre_rollback",
	}, false)
	if err != nil {
		return RollbackResult{}, fmt.Errorf("capture safety snapshot: %w", err)
	}

	curEntries, _, err := e.scanWorking(ctx, idx.StatCache, false, nil, nil)
	if err != nil {
		return RollbackResult{}, err
	}
	curMap := make(map[string]FileEntry, len(curEntries))
	for _, f := range curEntries {
		curMap[f.Path] = f
	}
	targetMap := make(map[string]FileEntry, len(targetSnap.Files))
	for _, f := range targetSnap.Files {
		targetMap[f.Path] = f
	}

	res := RollbackResult{
		TargetID:         resolvedTarget,
		SafetySnapshotID: safetyMeta.ID,
		Restored:         []string{},
		Deleted:          []string{},
	}

	// Restore modified or deleted files from targetSnap.
	for _, tf := range targetSnap.Files {
		if filter != nil && !filter[tf.Path] {
			continue
		}
		if cf, exists := curMap[tf.Path]; exists && cf.SHA256 == tf.SHA256 {
			res.Unchanged++
			continue
		}
		data, err := e.getObject(tf.SHA256)
		if err != nil {
			return res, fmt.Errorf("read object %s (%s): %w", tf.Path, tf.SHA256, err)
		}
		dst := filepath.Join(e.root, filepath.FromSlash(tf.Path))
		mode := fs.FileMode(tf.Mode)
		if mode == 0 {
			mode = 0644
		}
		if err := writeFileAtomic(dst, data, mode); err != nil {
			return res, fmt.Errorf("restore %s: %w", tf.Path, err)
		}
		res.Restored = append(res.Restored, tf.Path)
	}

	// Delete files that did not exist in targetSnap.
	for _, cf := range curEntries {
		if filter != nil && !filter[cf.Path] {
			continue
		}
		if _, exists := targetMap[cf.Path]; exists {
			continue
		}
		dst := filepath.Join(e.root, filepath.FromSlash(cf.Path))
		if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
			return res, fmt.Errorf("delete %s: %w", cf.Path, err)
		}
		e.cleanEmptyParents(filepath.Dir(dst))
		res.Deleted = append(res.Deleted, cf.Path)
	}

	sort.Strings(res.Restored)
	sort.Strings(res.Deleted)
	return res, nil
}

// Prune removes old snapshots while keeping the baseline and the newest keepLast
// snapshots, then garbage-collects unreferenced objects.
func (e *Engine) Prune(keepLast int) (int, error) {
	if keepLast < 1 {
		keepLast = 1
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	idx, err := e.loadIndexLocked()
	if err != nil {
		return 0, err
	}
	if len(idx.Snapshots) <= keepLast {
		return 0, nil
	}

	cutoff := len(idx.Snapshots) - keepLast
	kept := make([]SnapshotMeta, 0, keepLast+1)
	removed := 0
	for i, m := range idx.Snapshots {
		if i < cutoff && m.ID != idx.BaselineID {
			_ = os.Remove(e.manifestPath(m.ID))
			removed++
			continue
		}
		kept = append(kept, m)
	}
	idx.Snapshots = kept
	if err := e.saveIndexLocked(idx); err != nil {
		return removed, err
	}

	// Mark-and-sweep objects referenced by remaining snapshots.
	live := make(map[string]bool)
	for _, m := range idx.Snapshots {
		if snap, err := e.loadManifestLocked(m.ID); err == nil {
			for _, f := range snap.Files {
				live[f.SHA256] = true
			}
		}
	}
	objRoot := filepath.Join(e.storeDir, "objects")
	_ = filepath.WalkDir(objRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(objRoot, p)
		if err != nil {
			return nil
		}
		sum := strings.ReplaceAll(filepath.ToSlash(rel), "/", "")
		if !live[sum] {
			_ = os.Remove(p)
		}
		return nil
	})
	return removed, nil
}

func (e *Engine) cleanEmptyParents(dir string) {
	for {
		if dir == e.root || !strings.HasPrefix(dir, e.root+string(filepath.Separator)) {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) > 0 {
			return
		}
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

func (e *Engine) scanWorkingPaths(ctx context.Context, pathFilter map[string]bool, cache map[string]statCacheEntry, wantBytes func(relSlash, sum string) bool) ([]FileEntry, map[string][]byte, error) {
	matcher := loadIgnoreMatcher(e.root)
	entries := make([]FileEntry, 0, len(pathFilter))
	var keptBytes map[string][]byte
	if wantBytes != nil {
		keptBytes = make(map[string][]byte, len(pathFilter))
	}
	for relSlash := range pathFilter {
		if ctx != nil && ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if matcher.match(relSlash, false) {
			continue
		}
		p := filepath.Join(e.root, filepath.FromSlash(relSlash))
		info, err := os.Lstat(p)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			continue
		}
		size := info.Size()
		if size > MaxTrackFileBytes {
			continue
		}
		mtimeNS := info.ModTime().UnixNano()
		var sum string
		if cached, ok := cache[relSlash]; ok && cached.Size == size && cached.ModTimeNS == mtimeNS && cached.SHA256 != "" {
			sum = cached.SHA256
		}
		if sum == "" {
			data, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			h := sha256.Sum256(data)
			sum = hex.EncodeToString(h[:])
			if wantBytes != nil && len(data) <= MaxDiffBytes && wantBytes(relSlash, sum) {
				keptBytes[relSlash] = data
			}
		}
		entries = append(entries, FileEntry{
			Path:      relSlash,
			SHA256:    sum,
			Size:      size,
			Mode:      uint32(info.Mode().Perm()),
			ModTimeNS: mtimeNS,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})
	return entries, keptBytes, nil
}

func (e *Engine) scanWorking(ctx context.Context, cache map[string]statCacheEntry, storeObjects bool, keptBytes map[string][]byte, wantBytes func(relSlash, sum string) bool) ([]FileEntry, int64, error) {
	matcher := loadIgnoreMatcher(e.root)
	var entries []FileEntry
	var totalBytes int64
	var readBytes int64

	err := filepath.WalkDir(e.root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if p == e.root {
			return nil
		}
		// Skip symlinks so we never escape root or loop.
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(e.root, p)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if matcher.match(relSlash, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}

		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		size := info.Size()
		if size > MaxTrackFileBytes {
			return nil
		}
		mtimeNS := info.ModTime().UnixNano()

		var sum string
		if cached, ok := cache[relSlash]; ok && cached.Size == size && cached.ModTimeNS == mtimeNS && cached.SHA256 != "" {
			if !storeObjects {
				sum = cached.SHA256
			} else if _, err := os.Stat(e.objectPath(cached.SHA256)); err == nil {
				sum = cached.SHA256
			}
		}

		if sum == "" {
			data, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			readBytes += int64(len(data))
			if readBytes > MaxScanBytes {
				return errWorkspaceTooLarge(e.root, len(entries))
			}
			if storeObjects {
				sum, err = e.putObject(data)
				if err != nil {
					return err
				}
			} else {
				h := sha256.Sum256(data)
				sum = hex.EncodeToString(h[:])
				if keptBytes != nil && wantBytes != nil && len(data) <= MaxDiffBytes && wantBytes(relSlash, sum) {
					keptBytes[relSlash] = data
				}
			}
		}

		entries = append(entries, FileEntry{
			Path:      relSlash,
			SHA256:    sum,
			Size:      size,
			Mode:      uint32(info.Mode().Perm()),
			ModTimeNS: mtimeNS,
		})
		totalBytes += size
		if len(entries) > MaxScanFiles {
			return errWorkspaceTooLarge(e.root, len(entries))
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})
	return entries, totalBytes, nil
}

func errWorkspaceTooLarge(root string, files int) error {
	return fmt.Errorf("workspace too large to snapshot (%d files seen under %s, limit %d): narrow the workspace directory or add ignores to .gitignore",
		files, root, MaxScanFiles)
}

func makePathFilter(paths []string) map[string]bool {
	if len(paths) == 0 {
		return nil
	}
	m := make(map[string]bool, len(paths))
	for _, p := range paths {
		clean := filepath.ToSlash(filepath.Clean(p))
		if clean != "" && clean != "." {
			m[clean] = true
		}
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

// ReadBranchHint reads .git/HEAD directly (pure file read, no git subprocess)
// to display the current branch name if the workspace happens to be a git repo.
func ReadBranchHint(root string) string {
	headPath := filepath.Join(root, ".git", "HEAD")
	info, err := os.Stat(headPath)
	if err != nil {
		// Could be a git worktree where .git is a file containing "gitdir: ...".
		dotGit, err2 := os.ReadFile(filepath.Join(root, ".git"))
		if err2 != nil {
			return ""
		}
		line := strings.TrimSpace(string(dotGit))
		if strings.HasPrefix(line, "gitdir:") {
			gd := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
			if !filepath.IsAbs(gd) {
				gd = filepath.Join(root, gd)
			}
			headPath = filepath.Join(gd, "HEAD")
		} else {
			return ""
		}
	} else if info.IsDir() {
		return ""
	}
	raw, err := os.ReadFile(headPath)
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(raw))
	const refPrefix = "ref: refs/heads/"
	if strings.HasPrefix(s, refPrefix) {
		return strings.TrimPrefix(s, refPrefix)
	}
	if len(s) >= 8 {
		return s[:8]
	}
	return s
}
