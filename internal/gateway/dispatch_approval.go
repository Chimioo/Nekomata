package gateway

import (
	"context"

	"nekomata/api"
)

// dispatchApproval owns the approval slice of the NMP method table. Scope and auth
// checks happen earlier in Dispatch; this function only routes methods.
func (s *Server) dispatchApproval(ctx context.Context, connID string, req api.Request, p map[string]any, ac api.AdvancedCore, adv bool) (any, *api.RPCError) {
	switch req.Method {
	case "approval/respond":
		id := pstr(p, "approval_id")
		decision := pstr(p, "decision")
		device := pstr(p, "device_id")
		ap, _ := s.approvals.Get(id)
		if want := pstr(p, "thread_id"); want != "" && ap.ThreadID != "" && want != ap.ThreadID {
			return nil, api.NewError(api.CodeScope, "approval thread mismatch", "scope", false)
		}
		won, status := s.approvals.Respond(id, decision == "allow" || decision == "approved", device, pmap(p, "memo"))
		if won {
			// Fan out resolution so every attached UI clears the card;
			// trust approvals are threadless ("") and reach all conns.
			s.PublishEvent(ap.ThreadID, "approval/resolved", map[string]any{
				"approval_id": id, "thread_id": ap.ThreadID, "kind": ap.Kind, "status": status,
			})
		}
		if won && ap.Kind == "trust" && adv && (status == "approved") {
			projectID, _ := ap.Request["project_id"].(string)
			if projectID == "" {
				projectID = "default"
			}
			_ = ac.ApproveTrust(projectID, device)
		}
		return map[string]any{"ok": true, "winner": won, "status": status}, nil
	case "approval/list":
		if !adv {
			return unsupported()
		}
		list, err := ac.ListApprovals(pstr(p, "thread_id"), pstr(p, "status"), intOrDefault(pint(p, "limit"), 100))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"approvals": list}, nil
	case "approval/get":
		if !adv {
			return unsupported()
		}
		a, err := ac.GetApproval(pstr(p, "approval_id"))
		if err != nil {
			return nil, toRPC(err)
		}
		return a, nil
	case "elicit/respond":
		id := pstr(p, "elicit_id", "requestId", "request_id")
		if want := pstr(p, "thread_id"); want != "" {
			if e, ok := s.approvals.GetElicit(id); ok && e.ThreadID != "" && want != e.ThreadID {
				return nil, api.NewError(api.CodeScope, "elicit thread mismatch", "scope", false)
			}
		}
		resp := pmap(p, "result", "response")
		if resp == nil {
			if ans, ok := p["answer"].(string); ok {
				resp = map[string]any{"answer": ans}
			}
		}
		if s.approvals.ElicitRespond(id, resp) {
			if adv {
				_ = ac.ResolveElicitation(id, resp)
			}
			return map[string]any{"ok": true}, nil
		}
		if adv {
			if err := ac.ResolveElicitation(id, resp); err != nil {
				return nil, toRPC(err)
			}
			return map[string]any{"ok": true}, nil
		}
		return map[string]any{"ok": false}, nil
	case "elicit/list":
		if !adv {
			return unsupported()
		}
		list, err := ac.ListElicitations(pstr(p, "thread_id"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"elicitations": list}, nil

	default:
		return unknownMethod(req.Method)
	}
}
