package gateway

import (
	"context"

	"nekomata/api"
)

// dispatchSkillHook owns the skillhook slice of the NMP method table. Scope and auth
// checks happen earlier in Dispatch; this function only routes methods.
func (s *Server) dispatchSkillHook(ctx context.Context, connID string, req api.Request, p map[string]any, ac api.AdvancedCore, adv bool) (any, *api.RPCError) {
	switch req.Method {
	case "skill/list":
		var list []map[string]any
		if adv {
			list = ac.SkillList(pstr(p, "scope"))
		}
		return map[string]any{"skills": list}, nil
	case "skill/read":
		if !adv {
			return unsupported()
		}
		content, err := ac.SkillRead(pstr(p, "name"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"content": content}, nil
	case "skill/save":
		if !adv {
			return unsupported()
		}
		if err := ac.SkillSave(pstr(p, "name"), pstr(p, "scope"), pmap(p, "config")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "skill/delete":
		if !adv {
			return unsupported()
		}
		if err := ac.SkillDelete(pstr(p, "name"), pstr(p, "scope")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "skill/setEnabled":
		if !adv {
			return unsupported()
		}
		ver, err := ac.SkillSetEnabled(pstr(p, "name"), pbool(p, "enabled"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"version": ver}, nil
	case "skill/reload":
		if !adv {
			return unsupported()
		}
		list, err := ac.SkillReload()
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"skills": list}, nil
	case "hook/list":
		var list []map[string]any
		if adv {
			list = ac.HookList()
		}
		return map[string]any{"hooks": list}, nil
	case "hook/test":
		if !adv {
			return unsupported()
		}
		res, err := ac.HookTest(pstr(p, "event"), pmap(p, "payload"))
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil

	default:
		return unknownMethod(req.Method)
	}
}
