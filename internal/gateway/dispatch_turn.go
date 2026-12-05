package gateway

import (
	"context"

	"nekomata/api"
)

// dispatchTurn owns the turn slice of the NMP method table. Scope and auth
// checks happen earlier in Dispatch; this function only routes methods.
func (s *Server) dispatchTurn(ctx context.Context, connID string, req api.Request, p map[string]any, ac api.AdvancedCore, adv bool) (any, *api.RPCError) {
	switch req.Method {
	case "turn/start":
		text := pstr(p, "message", "text")
		if adv {
			ov := pmap(p, "overrides")
			if pid := pstr(p, "provider_id", "providerId"); pid != "" {
				if ov == nil {
					ov = map[string]any{}
				}
				ov["provider_id"] = pid
			}
			if mod := pstr(p, "model"); mod != "" {
				if ov == nil {
					ov = map[string]any{}
				}
				ov["model"] = mod
			}
			if eff := pstr(p, "reasoning_effort", "reasoningEffort"); eff != "" {
				if ov == nil {
					ov = map[string]any{}
				}
				ov["reasoning_effort"] = eff
			}
			turnID, err := ac.StartTurnFull(pstr(p, "thread_id"), text, attachments(p), ov, pstr(p, "client_req_id"))
			if err != nil {
				return nil, toRPC(err)
			}
			return map[string]any{"turn_id": turnID}, nil
		}
		providerID := pstr(p, "provider_id")
		model := pstr(p, "model")
		if providerID == "" {
			providerID = "fake"
		}
		if model == "" {
			model = "fake-1"
		}
		turnID, err := s.core.StartTurn(pstr(p, "thread_id"), text, providerID, model)
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"turn_id": turnID}, nil
	case "turn/steer":
		if !adv {
			return unsupported()
		}
		if err := ac.SteerTurn(pstr(p, "thread_id"), pstr(p, "message", "text")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "turn/compact":
		if !adv {
			return unsupported()
		}
		item, err := ac.CompactThread(pstr(p, "thread_id"), pstr(p, "focus"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"item": item}, nil
	case "turn/interrupt":
		if !adv {
			return unsupported()
		}
		if err := ac.InterruptTurn(pstr(p, "thread_id", "threadId")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil

	default:
		return unknownMethod(req.Method)
	}
}
