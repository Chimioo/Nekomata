package gateway

import (
	"context"

	"nekomata/api"
	"nekomata/internal/obs"
)

// dispatchSystem owns the system slice of the NMP method table. Scope and auth
// checks happen earlier in Dispatch; this function only routes methods.
func (s *Server) dispatchSystem(ctx context.Context, connID string, req api.Request, p map[string]any, ac api.AdvancedCore, adv bool) (any, *api.RPCError) {
	switch req.Method {
	case "system/info":
		info := map[string]any{
			"bin_ver": s.Version, "protocol_ver": api.Protocol, "min_compatible": api.Protocol,
			"capabilities": map[string]any{"sandbox": s.Sandbox, "features": s.Features},
			"metrics":      s.Metrics(),
		}
		if adv {
			if trusted, fp, err := ac.TrustStatus("default"); err == nil {
				info["trust"] = map[string]any{"trusted": trusted, "fingerprint": fp}
			}
		}
		return info, nil
	case "system/ping":
		return map[string]any{"server_time": s.Now(), "echo": p["id"]}, nil
	case "system/doctor":
		checks := []map[string]any{
			{"name": "sandbox", "status": "warn", "detail": "capability=" + s.Sandbox},
			{"name": "protocol", "status": "ok", "detail": api.Protocol},
		}
		for _, c := range obs.Doctor() {
			checks = append(checks, map[string]any{"name": c.Name, "status": c.Status, "detail": c.Detail})
		}
		return map[string]any{"checks": checks}, nil
	case "system/usage":
		if !adv {
			return unsupported()
		}
		list, err := ac.Usage(pstr(p, "thread_id"), intOrDefault(pint(p, "limit"), 100))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"usage": list}, nil
	case "system/config":
		return map[string]any{"ok": true}, nil
	case "system/requests":
		if !adv {
			return unsupported()
		}
		return map[string]any{"requests": ac.RequestLog(pstr(p, "thread_id"))}, nil
	default:
		return unknownMethod(req.Method)
	}
}
