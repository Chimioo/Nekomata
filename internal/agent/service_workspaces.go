package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"nekomata/api"
	"nekomata/internal/domain"
	"nekomata/internal/errx"
	"nekomata/internal/snapshot"
	"nekomata/internal/workspace"
)

func (s *Service) requireWorkspaces() (*workspace.Manager, error) {
	if s.WsManager == nil {
		return nil, errx.InvalidConfig("workspaces unavailable (single-root Core)")
	}
	return s.WsManager, nil
}

// WorkspaceList returns default first, then creation order.
func (s *Service) WorkspaceList() ([]map[string]any, error) {
	mgr, err := s.requireWorkspaces()
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0)
	for _, w := range mgr.List() {
		out = append(out, s.workspaceView(w))
	}
	return out, nil
}

// workspaceView renders one workspace for NMP (trust included).
func (s *Service) workspaceView(w workspace.Workspace) map[string]any {
	trusted, fp, _ := s.TrustStatus(w.ID)
	return map[string]any{
		"id": w.ID, "name": w.Name, "path": w.Path,
		"branch": w.Branch, "base": w.Base, "linked": w.Linked,
		"created_at": w.CreatedAt, "trusted": trusted, "fingerprint": fp,
	}
}

// WorkspaceCreate provisions an isolated directory (git worktree when the main
// root is a repo, plain directory otherwise). ID is derived from name.
func (s *Service) WorkspaceCreate(name, branch, base string) (map[string]any, error) {
	mgr, err := s.requireWorkspaces()
	if err != nil {
		return nil, err
	}
	w, err := mgr.Create(name, branch, base)
	if err != nil {
		return nil, err
	}
	_ = s.R.st.CreateProject(context.Background(), w.ID, w.Name, w.Path)
	res := s.workspaceView(w)
	s.Broadcast("", "workspace/created", map[string]any{"workspace": res})
	return res, nil
}

// WorkspaceAdd registers an existing directory as a workspace. No files are
// created or moved; removing it later only unregisters the record.
func (s *Service) WorkspaceAdd(name, path string) (map[string]any, error) {
	mgr, err := s.requireWorkspaces()
	if err != nil {
		return nil, err
	}
	w, err := mgr.Add(name, path)
	if err != nil {
		return nil, err
	}
	_ = s.R.st.CreateProject(context.Background(), w.ID, w.Name, w.Path)
	res := s.workspaceView(w)
	s.Broadcast("", "workspace/created", map[string]any{"workspace": res})
	return res, nil
}

// WorkspaceRemove deletes the directory and its record. Threads bound to the
// workspace block removal unless force is set (opencode worktree_remove).
func (s *Service) WorkspaceRemove(id string, force bool) error {
	mgr, err := s.requireWorkspaces()
	if err != nil {
		return err
	}
	if id == "" || id == "default" {
		return errx.InvalidConfig("cannot remove the default workspace")
	}
	if ths, _, err := s.R.st.ListThreads(context.Background(), id, 2, ""); err == nil && len(ths) > 0 && !force {
		return errx.Conflict("workspace has threads; move them or retry with force")
	}
	if err := mgr.Remove(id, force); err != nil {
		return err
	}
	s.Broadcast("", "workspace/removed", map[string]any{"workspace_id": id})
	return nil
}

// ThreadMove rebinds a thread to another workspace (opencode session_move).
// It takes effect at the next safe boundary: the next turn resolves the new
// root via the stored ProjectID, and the UI should attach the new workspace.
func (s *Service) ThreadMove(threadID, workspaceID string) (api.Thread, error) {
	if threadID == "" || workspaceID == "" {
		return api.Thread{}, errx.InvalidConfig("thread_id and workspace_id are required")
	}
	mgr, err := s.requireWorkspaces()
	if err != nil {
		return api.Thread{}, err
	}
	if _, err := mgr.Get(workspaceID); err != nil {
		return api.Thread{}, errx.NotFound("workspace not found: " + workspaceID)
	}
	_ = s.R.st.CreateProject(context.Background(), workspaceID, workspaceID, mgr.PathForOrDefault(workspaceID))
	if err := s.R.st.UpdateThread(context.Background(), threadID, func(t *domain.Thread) error {
		t.ProjectID = workspaceID
		return nil
	}); err != nil {
		return api.Thread{}, err
	}
	th, err := s.R.st.GetThread(context.Background(), threadID)
	if err != nil {
		return api.Thread{}, err
	}
	s.ensureSessionStartSnapshot(context.Background(), workspaceID, threadID)
	out := toAPIThread(th)
	s.Broadcast(threadID, "thread/updated", map[string]any{"thread": out, "workspace_id": workspaceID})
	return out, nil
}

func (s *Service) workspaceDir(workspaceID string) (string, error) {
	dir := ""
	if s.WsManager != nil {
		dir = s.WsManager.PathForOrDefault(workspaceID)
	} else if s.R != nil {
		dir = s.R.WorkspaceRoot
	}
	if dir == "" {
		return "", errx.InvalidConfig("workspace directory unavailable")
	}
	return dir, nil
}

func (s *Service) snapshotEngineFor(workspaceID string) (*snapshot.Engine, error) {
	dir, err := s.workspaceDir(workspaceID)
	if err != nil {
		return nil, err
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.snapshots == nil {
		s.snapshots = make(map[string]*snapshot.Engine)
	}
	if eng, ok := s.snapshots[absDir]; ok {
		return eng, nil
	}
	eng, err := snapshot.NewEngine(absDir, "")
	if err != nil {
		return nil, err
	}
	s.snapshots[absDir] = eng
	return eng, nil
}

func (s *Service) hasWorkspaceSnapshotRoot() bool {
	return s.WsManager != nil || (s.R != nil && s.R.WorkspaceRoot != "" && s.R.WorkspaceRoot != ".")
}

func (s *Service) captureSessionStartSnapshot(ctx context.Context, workspaceID, threadID string) {
	if !s.hasWorkspaceSnapshotRoot() || strings.TrimSpace(threadID) == "" {
		return
	}
	eng, err := s.snapshotEngineFor(workspaceID)
	if err != nil {
		return
	}
	if _, err := eng.EnsureBaseline(ctx); err != nil {
		return
	}
	_, _ = eng.Capture(ctx, snapshot.CaptureOpts{
		Label:    "session start",
		Kind:     "session_start",
		ThreadID: threadID,
	})
}

func (s *Service) ensureSessionStartSnapshot(ctx context.Context, workspaceID, threadID string) {
	if !s.hasWorkspaceSnapshotRoot() || strings.TrimSpace(threadID) == "" {
		return
	}
	eng, err := s.snapshotEngineFor(workspaceID)
	if err != nil {
		return
	}
	if _, ok, err := eng.FirstForThread(threadID); err == nil && ok {
		return
	}
	s.captureSessionStartSnapshot(ctx, workspaceID, threadID)
}

func (s *Service) onTurnStartSnapshot(ctx context.Context, workspaceID, threadID, turnID string) {
	if !s.hasWorkspaceSnapshotRoot() {
		return
	}
	eng, err := s.snapshotEngineFor(workspaceID)
	if err != nil {
		return
	}
	if _, err := eng.EnsureBaseline(ctx); err != nil {
		return
	}
	_, _ = eng.Capture(ctx, snapshot.CaptureOpts{
		Label:    "before turn",
		Kind:     "pre_turn",
		ThreadID: threadID,
		TurnID:   turnID,
	})
}

func (s *Service) onTurnEndSnapshot(ctx context.Context, workspaceID, threadID, turnID, status string) {
	if s.WsManager == nil && (s.R == nil || s.R.WorkspaceRoot == "" || s.R.WorkspaceRoot == ".") {
		return
	}
	eng, err := s.snapshotEngineFor(workspaceID)
	if err != nil {
		return
	}
	diff, err := eng.Diff(ctx, snapshot.RefLatest, snapshot.RefWorking, snapshot.DiffOpts{SkipContent: true})
	if err != nil || len(diff.Files) == 0 {
		return
	}
	_, _ = eng.Capture(ctx, snapshot.CaptureOpts{
		Label:    "after turn (" + status + ")",
		Kind:     "post_turn",
		ThreadID: threadID,
		TurnID:   turnID,
	})
}

func (s *Service) onToolCompleteDiff(ctx context.Context, workspaceID, threadID, turnID, toolName string, readOnly bool) {
	if readOnly {
		return
	}
	if s.WsManager == nil && (s.R == nil || s.R.WorkspaceRoot == "" || s.R.WorkspaceRoot == ".") {
		return
	}
	s.broadcastWorkspaceDiff(workspaceID, threadID)
}

func (s *Service) broadcastWorkspaceDiff(workspaceID, threadID string) {
	if workspaceID == "" {
		workspaceID = "default"
	}
	var (
		diffMap map[string]any
		err     error
	)
	if threadID != "" {
		diffMap, err = s.WorkspaceThreadDiff(workspaceID, threadID)
	} else {
		diffMap, err = s.WorkspaceDiff(workspaceID)
	}
	if err != nil {
		return
	}
	diffMap["workspace_id"] = workspaceID
	if threadID != "" {
		diffMap["thread_id"] = threadID
	}
	s.Broadcast(threadID, "workspace/diff_updated", diffMap)
}

// WorkspaceDiff returns Nekomata's lightweight, git-free unified diffs for the
// given workspace (baseline vs current working directory).
func (s *Service) WorkspaceDiff(workspaceID string) (map[string]any, error) {
	eng, err := s.snapshotEngineFor(workspaceID)
	if err != nil {
		return nil, err
	}
	if _, err := eng.EnsureBaseline(context.Background()); err != nil {
		return nil, err
	}
	res, err := eng.Diff(context.Background(), snapshot.RefBaseline, snapshot.RefWorking, snapshot.DiffOpts{})
	if err != nil {
		return nil, err
	}
	return diffResultToMap(eng.Root(), res), nil
}

// WorkspaceThreadDiff returns unified diffs caused since the start of threadID's
// session (its earliest recorded snapshot vs current working directory).
// This is the conversation-scoped diff shown in Review: only files touched
// since this dialogue started. If threadID is empty, it falls back to
// WorkspaceDiff(workspaceID) (whole-workspace baseline diff).
func (s *Service) WorkspaceThreadDiff(workspaceID, threadID string) (map[string]any, error) {
	if strings.TrimSpace(threadID) == "" {
		return s.WorkspaceDiff(workspaceID)
	}
	eng, err := s.snapshotEngineFor(workspaceID)
	if err != nil {
		return nil, err
	}
	first, ok, err := eng.FirstForThread(threadID)
	if err != nil {
		return nil, err
	}
	if !ok {
		// Old threads / forks created before snapshots existed have no anchor
		// yet. Anchor now so this conversation's future edits are tracked
		// instead of forever returning empty.
		s.ensureSessionStartSnapshot(context.Background(), workspaceID, threadID)
		first, ok, err = eng.FirstForThread(threadID)
		if err != nil {
			return nil, err
		}
	}
	if !ok {
		return diffResultToMap(eng.Root(), snapshot.DiffResult{
			Engine: "nekomata",
			ToID:   snapshot.RefWorking,
			Branch: snapshot.ReadBranchHint(eng.Root()),
			Files:  []snapshot.FileDiff{},
		}), nil
	}
	res, err := eng.Diff(context.Background(), first.ID, snapshot.RefWorking, snapshot.DiffOpts{})
	if err != nil {
		return nil, err
	}
	return diffResultToMap(eng.Root(), res), nil
}

// WorkspaceSnapshots lists snapshots for a workspace (newest first).
func (s *Service) WorkspaceSnapshots(workspaceID, threadID string, limit int) ([]map[string]any, error) {
	eng, err := s.snapshotEngineFor(workspaceID)
	if err != nil {
		return nil, err
	}
	list, err := eng.List(threadID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list))
	for _, m := range list {
		out = append(out, snapshotMetaToMap(m))
	}
	return out, nil
}

// WorkspaceSnapshotCreate captures a manual checkpoint snapshot.
func (s *Service) WorkspaceSnapshotCreate(workspaceID, label, threadID string) (map[string]any, error) {
	eng, err := s.snapshotEngineFor(workspaceID)
	if err != nil {
		return nil, err
	}
	if label == "" {
		label = "manual checkpoint"
	}
	meta, err := eng.Capture(context.Background(), snapshot.CaptureOpts{
		Label:    label,
		Kind:     "checkpoint",
		ThreadID: threadID,
	})
	if err != nil {
		return nil, err
	}
	return snapshotMetaToMap(meta), nil
}

// WorkspaceCompare compares any two snapshots or a snapshot against the live working tree.
func (s *Service) WorkspaceCompare(workspaceID, fromID, toID string, paths []string) (map[string]any, error) {
	eng, err := s.snapshotEngineFor(workspaceID)
	if err != nil {
		return nil, err
	}
	res, err := eng.Diff(context.Background(), fromID, toID, snapshot.DiffOpts{Paths: paths})
	if err != nil {
		return nil, err
	}
	return diffResultToMap(eng.Root(), res), nil
}

// WorkspaceRollback restores the workspace (or specific paths) to snapshotID.
// A safety pre_rollback snapshot is always captured first.
func (s *Service) WorkspaceRollback(workspaceID, snapshotID string, paths []string) (map[string]any, error) {
	eng, err := s.snapshotEngineFor(workspaceID)
	if err != nil {
		return nil, err
	}
	rb, err := eng.Rollback(context.Background(), snapshotID, paths)
	if err != nil {
		return nil, err
	}
	s.Broadcast("", "workspace/rolled_back", map[string]any{
		"workspace_id":       workspaceID,
		"target_id":          rb.TargetID,
		"safety_snapshot_id": rb.SafetySnapshotID,
		"restored":           rb.Restored,
		"deleted":            rb.Deleted,
	})
	s.broadcastWorkspaceDiff(workspaceID, "")
	return map[string]any{
		"target_id":          rb.TargetID,
		"safety_snapshot_id": rb.SafetySnapshotID,
		"restored":           rb.Restored,
		"deleted":            rb.Deleted,
		"unchanged":          rb.Unchanged,
	}, nil
}

// WorkspaceBaselineReset resets the workspace baseline to the current working tree.
func (s *Service) WorkspaceBaselineReset(workspaceID string) (map[string]any, error) {
	eng, err := s.snapshotEngineFor(workspaceID)
	if err != nil {
		return nil, err
	}
	meta, err := eng.ResetBaseline(context.Background())
	if err != nil {
		return nil, err
	}
	s.broadcastWorkspaceDiff(workspaceID, "")
	return snapshotMetaToMap(meta), nil
}

func snapshotMetaToMap(m snapshot.SnapshotMeta) map[string]any {
	return map[string]any{
		"id":          m.ID,
		"parent_id":   m.ParentID,
		"thread_id":   m.ThreadID,
		"turn_id":     m.TurnID,
		"label":       m.Label,
		"kind":        m.Kind,
		"created_at":  m.CreatedAt,
		"file_count":  m.FileCount,
		"total_bytes": m.TotalBytes,
	}
}

func diffResultToMap(root string, res snapshot.DiffResult) map[string]any {
	_, gitErr := os.Stat(filepath.Join(root, ".git"))
	files := make([]map[string]any, 0, len(res.Files))
	for _, f := range res.Files {
		files = append(files, map[string]any{
			"path":      f.Path,
			"old_path":  f.OldPath,
			"status":    string(f.Status),
			"additions": f.Additions,
			"deletions": f.Deletions,
			"diff":      f.Diff,
			"is_binary": f.IsBinary,
		})
	}
	return map[string]any{
		"engine":    res.Engine,
		"from_id":   res.FromID,
		"to_id":     res.ToID,
		"is_git":    gitErr == nil,
		"branch":    res.Branch,
		"files":     files,
		"additions": res.Additions,
		"deletions": res.Deletions,
	}
}
