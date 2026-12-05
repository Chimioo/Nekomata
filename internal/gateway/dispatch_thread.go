package gateway

import (
	"context"

	"nekomata/api"
)

// dispatchThread owns the thread slice of the NMP method table. Scope and auth
// checks happen earlier in Dispatch; this function only routes methods.
func (s *Server) dispatchThread(ctx context.Context, connID string, req api.Request, p map[string]any, ac api.AdvancedCore, adv bool) (any, *api.RPCError) {
	switch req.Method {
	case "thread/create":
		projectID := pstr(p, "project_id")
		th, err := s.core.CreateThread(projectID, pstr(p, "title"))
		if err != nil {
			return nil, toRPC(err)
		}
		if adv {
			if id, fp, trusted := s.ensureTrustApproval(projectID); !trusted {
				// First open: request an admin trust confirmation (Plan 04 §5).
				// thread/attach replays it with the real thread id, because this
				// event can race the UI mounting its subscription.
				s.PublishEvent("", "approval/request", map[string]any{
					"approval_id": id, "thread_id": "", "kind": "trust",
					"tool": "trust", "summary": "信任并允许读写工作区 " + projectID,
					"fingerprint": fp, "risk": "high",
				})
			}
		}
		return th, nil
	case "thread/list":
		if adv {
			limit := int(pint(p, "limit"))
			if limit <= 0 {
				limit = 50
			}
			ths, next, err := ac.ListThreadsPaged(pstr(p, "project_id"), limit, pstr(p, "cursor"), pbool(p, "archived"))
			if err != nil {
				return nil, toRPC(err)
			}
			return map[string]any{"threads": ths, "next_cursor": next}, nil
		}
		ths, err := s.core.ListThreads(pstr(p, "project_id"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"threads": ths}, nil
	case "thread/read":
		th, items, err := s.core.ReadThread(pstr(p, "thread_id"), pint(p, "after_seq"), intOrDefault(pint(p, "limit"), 200))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"thread": th, "items": items, "last_seq": th.LastSeq}, nil
	case "thread/fork":
		if !adv {
			return unsupported()
		}
		th, err := ac.ForkThread(pstr(p, "thread_id"), pint(p, "at_seq"), pstr(p, "title"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"thread": th}, nil
	case "thread/rename":
		if !adv {
			return unsupported()
		}
		if err := ac.UpdateThreadTitle(pstr(p, "thread_id"), pstr(p, "title")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "thread/autotitle":
		if !adv {
			return unsupported()
		}
		th, err := ac.GenerateThreadTitle(pstr(p, "thread_id"), pbool(p, "force"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"thread": th, "title": th.Title}, nil
	case "thread/archive":
		if !adv {
			return unsupported()
		}
		arch := 0
		if pbool(p, "archived") {
			arch = 1
		}
		if err := ac.ArchiveThread(pstr(p, "thread_id"), arch); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "thread/delete":
		if !adv {
			return unsupported()
		}
		if err := ac.ArchiveThread(pstr(p, "thread_id"), 2); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "thread/move":
		if !adv {
			return unsupported()
		}
		th, err := ac.ThreadMove(pstr(p, "thread_id"), pstr(p, "workspace_id", "project_id"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"thread": th}, nil
	case "thread/search":
		if !adv {
			return unsupported()
		}
		var pid *string
		if v := pstr(p, "project_id"); v != "" {
			pid = &v
		}
		hits, err := ac.SearchThreads(pstr(p, "query"), pid, intOrDefault(pint(p, "limit"), 50))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"hits": hits}, nil
	case "thread/attach":
		threadID := pstr(p, "thread_id")
		afterSeq := pint(p, "after_seq")
		limit := intOrDefault(pint(p, "limit"), 100)
		th, items, err := s.core.ReadThread(threadID, afterSeq, limit+1)
		if err != nil {
			return nil, toRPC(err)
		}
		if afterSeq > th.LastSeq {
			e := api.NewError(api.CodeConflict, "after_seq beyond last_seq", "conflict", false)
			e.Data.Details = map[string]any{"last_seq": th.LastSeq}
			return nil, e
		}
		hasMore := len(items) > limit
		if hasMore {
			items = items[:limit]
		}
		s.mu.Lock()
		s.sessions[connID] = threadID
		s.subs[connID] = threadID
		if s.presence[threadID] == nil {
			s.presence[threadID] = map[string]int64{}
		}
		s.presence[threadID][connID] = nowMs()
		s.mu.Unlock()
		if adv {
			// Workspace trust is project-scoped (thread_id ""), so it is not
			// covered by the per-thread replay below. Surface/create it on
			// every attach: this is the event the UI can always observe, even
			// when thread/create fired before it subscribed.
			pid := th.ProjectID
			if pid == "" {
				pid = "default"
			}
			if id, fp, trusted := s.ensureTrustApproval(pid); !trusted && id != "" {
				s.PublishEvent(threadID, "approval/request", map[string]any{
					"approval_id": id, "thread_id": threadID, "kind": "trust",
					"tool": "trust", "summary": "信任并允许读写工作区 " + pid,
					"fingerprint": fp, "risk": "high",
				})
			}
			// Replay pending approvals/elicitations across reconnect (Plan 01 §5).
			if list, err := ac.ListApprovals(threadID, "pending", 50); err == nil {
				for _, a := range list {
					s.PublishEvent(threadID, "approval/request", map[string]any{
						"approval_id": a["approval_id"], "thread_id": threadID, "tool": a["tool"],
						"kind": a["kind"], "summary": a["request"], "risk": "med",
					})
				}
			}
			if list, err := ac.ListElicitations(threadID); err == nil {
				for _, e := range list {
					s.PublishEvent(threadID, "elicit/request", map[string]any{
						"elicit_id": e["elicit_id"], "thread_id": threadID,
						"schema": e["schema"], "prompt": e["prompt"],
					})
				}
			}
		}
		return api.AttachResult{Thread: th, LastSeq: th.LastSeq, Replayed: len(items), HasMore: hasMore, CaughtUp: !hasMore}, nil
	case "thread/detach":
		s.mu.Lock()
		delete(s.subs, connID)
		delete(s.sessions, connID)
		s.mu.Unlock()
		return map[string]any{"ok": true}, nil
	default:
		return unknownMethod(req.Method)
	}
}
