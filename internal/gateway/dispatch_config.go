package gateway

import (
	"context"

	"nekomata/api"
)

// dispatchConfig owns the config slice of the NMP method table. Scope and auth
// checks happen earlier in Dispatch; this function only routes methods.
func (s *Server) dispatchConfig(ctx context.Context, connID string, req api.Request, p map[string]any, ac api.AdvancedCore, adv bool) (any, *api.RPCError) {
	switch req.Method {
	case "config/read":
		if !adv {
			return unsupported()
		}
		cfg, ver, err := ac.ConfigRead(pstr(p, "scope"), pstr(p, "project_id"), pstr(p, "thread_id"), pstrs(p, "keys"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"config": cfg, "version": ver}, nil
	case "config/write":
		if !adv {
			return unsupported()
		}
		ver, err := ac.ConfigWrite(pstr(p, "scope"), pstr(p, "project_id"), pstr(p, "thread_id"), pmap(p, "patch"), pstr(p, "actor_note", "actorNote"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"version": ver}, nil
	case "config/schema":
		if !adv {
			return unsupported()
		}
		return map[string]any{"jsonSchema": ac.ConfigSchema()}, nil
	default:
		return unknownMethod(req.Method)
	}
}
