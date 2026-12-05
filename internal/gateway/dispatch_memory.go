package gateway

import (
	"context"

	"nekomata/api"
)

// dispatchMemory owns the memory slice of the NMP method table. Scope and auth
// checks happen earlier in Dispatch; this function only routes methods.
func (s *Server) dispatchMemory(ctx context.Context, connID string, req api.Request, p map[string]any, ac api.AdvancedCore, adv bool) (any, *api.RPCError) {
	switch req.Method {
	case "memory/list":
		if !adv {
			return unsupported()
		}
		list, err := ac.MemoryList(pstr(p, "scope"), pstr(p, "scope_id"), intOrDefault(pint(p, "limit"), 50))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"memories": list}, nil
	case "memory/search":
		if !adv {
			return unsupported()
		}
		list, err := ac.MemorySearch(pstr(p, "query"), pstr(p, "scope"), pstr(p, "scope_id"), intOrDefault(pint(p, "limit"), 20))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"memories": list}, nil
	case "memory/write":
		if !adv {
			return unsupported()
		}
		id, err := ac.MemoryWrite(pstr(p, "scope"), pstr(p, "scope_id"), pstr(p, "kind"), pstr(p, "content"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"memory_id": id}, nil
	case "memory/update":
		if !adv {
			return unsupported()
		}
		if err := ac.MemoryUpdate(pstr(p, "memory_id", "id"), pmap(p, "patch")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "memory/delete":
		if !adv {
			return unsupported()
		}
		if err := ac.MemoryDelete(pstr(p, "memory_id", "id")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil

	default:
		return unknownMethod(req.Method)
	}
}
