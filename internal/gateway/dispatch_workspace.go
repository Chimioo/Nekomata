package gateway

import (
	"context"

	"nekomata/api"
)

// dispatchWorkspace owns the workspace slice of the NMP method table. Scope and auth
// checks happen earlier in Dispatch; this function only routes methods.
func (s *Server) dispatchWorkspace(ctx context.Context, connID string, req api.Request, p map[string]any, ac api.AdvancedCore, adv bool) (any, *api.RPCError) {
	switch req.Method {
	case "workspace/list":
		if !adv {
			return unsupported()
		}
		list, err := ac.WorkspaceList()
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"workspaces": list}, nil
	case "workspace/create":
		if !adv {
			return unsupported()
		}
		w, err := ac.WorkspaceCreate(pstr(p, "name"), pstr(p, "branch"), pstr(p, "base"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"workspace": w}, nil
	case "workspace/add":
		if !adv {
			return unsupported()
		}
		w, err := ac.WorkspaceAdd(pstr(p, "name"), pstr(p, "path"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"workspace": w}, nil
	case "workspace/remove":
		if !adv {
			return unsupported()
		}
		if err := ac.WorkspaceRemove(pstr(p, "id", "workspace_id"), pbool(p, "force")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "workspace/diff":
		if !adv {
			return unsupported()
		}
		wsID := pstr(p, "id", "workspace_id", "project_id")
		threadID := pstr(p, "thread_id")
		if threadID == "" {
			// Default to the conversation attached to this connection so the
			// Review panel shows this dialogue's diff, not the whole workspace.
			s.mu.Lock()
			threadID = s.sessions[connID]
			s.mu.Unlock()
		}
		var (
			res map[string]any
			err error
		)
		if threadID != "" {
			res, err = ac.WorkspaceThreadDiff(wsID, threadID)
		} else {
			res, err = ac.WorkspaceDiff(wsID)
		}
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil
	case "workspace/snapshots":
		if !adv {
			return unsupported()
		}
		list, err := ac.WorkspaceSnapshots(
			pstr(p, "id", "workspace_id", "project_id"),
			pstr(p, "thread_id"),
			int(pint(p, "limit")),
		)
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"snapshots": list}, nil
	case "workspace/snapshot":
		if !adv {
			return unsupported()
		}
		snap, err := ac.WorkspaceSnapshotCreate(
			pstr(p, "id", "workspace_id", "project_id"),
			pstr(p, "label"),
			pstr(p, "thread_id"),
		)
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"snapshot": snap}, nil
	case "workspace/compare":
		if !adv {
			return unsupported()
		}
		res, err := ac.WorkspaceCompare(
			pstr(p, "id", "workspace_id", "project_id"),
			pstr(p, "from_id", "from"),
			pstr(p, "to_id", "to"),
			pstrs(p, "paths"),
		)
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil
	case "workspace/rollback":
		if !adv {
			return unsupported()
		}
		res, err := ac.WorkspaceRollback(
			pstr(p, "id", "workspace_id", "project_id"),
			pstr(p, "snapshot_id", "target_id"),
			pstrs(p, "paths"),
		)
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil
	case "workspace/baseline_reset":
		if !adv {
			return unsupported()
		}
		snap, err := ac.WorkspaceBaselineReset(pstr(p, "id", "workspace_id", "project_id"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"snapshot": snap}, nil
	default:
		return unknownMethod(req.Method)
	}
}
