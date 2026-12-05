package gateway

import (
	"context"

	"nekomata/api"
)

// dispatchMCP owns the mcp slice of the NMP method table. Scope and auth
// checks happen earlier in Dispatch; this function only routes methods.
func (s *Server) dispatchMCP(ctx context.Context, connID string, req api.Request, p map[string]any, ac api.AdvancedCore, adv bool) (any, *api.RPCError) {
	switch req.Method {
	case "mcp/list", "mcp/status":
		var list []map[string]any
		if adv {
			list = ac.MCPList()
		}
		return map[string]any{"servers": list}, nil
	case "mcp/tool_list":
		var list []map[string]any
		if adv {
			list = ac.MCPToolList(pstr(p, "server"))
		}
		return map[string]any{"tools": list}, nil
	case "mcp/call":
		if !adv {
			return unsupported()
		}
		text, err := ac.MCPCall(pstr(p, "server"), pstr(p, "tool", "name"), pstr(p, "args", "args_json", "arguments"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"result": text}, nil
	case "mcp/restart":
		if !adv {
			return unsupported()
		}
		if err := ac.MCPRestart(pstr(p, "server")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "mcp/test":
		if !adv {
			return unsupported()
		}
		res, err := ac.MCPTest(ctx, pstr(p, "server"))
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil
	case "mcp/setEnabled":
		if !adv {
			return unsupported()
		}
		if err := ac.MCPSetEnabled(ctx, pstr(p, "server"), pbool(p, "enabled")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "mcp/save":
		if !adv {
			return unsupported()
		}
		ver, err := ac.MCPSave(ctx, pstr(p, "server", "id"), pmap(p, "config"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"version": ver}, nil
	case "mcp/delete":
		if !adv {
			return unsupported()
		}
		ver, err := ac.MCPDelete(pstr(p, "server", "id"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"version": ver}, nil
	case "mcp/oauth_start":
		if !adv {
			return unsupported()
		}
		res, err := ac.MCPOAuthStart(pstr(p, "server"))
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil
	case "mcp/oauthCallback":
		if !adv {
			return unsupported()
		}
		res, err := ac.MCPOAuthCallback(pstr(p, "server"), pstr(p, "code"), pstr(p, "state"))
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil
	case "mcp/oauth_refresh":
		if !adv {
			return unsupported()
		}
		res, err := ac.MCPOAuthRefresh(pstr(p, "server"))
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil
	case "mcp/app_call":
		if !adv {
			return unsupported()
		}
		res, err := ac.MCPAppCall(pstr(p, "server"), pstr(p, "call_id", "callId"), pstr(p, "tool"), pstr(p, "args", "args_json", "payload"))
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil
	case "mcp/resource_list":
		var list []map[string]any
		if adv {
			list = ac.MCPResourceList(pstr(p, "server"))
		}
		return map[string]any{"resources": list}, nil
	case "mcp/resource_read":
		if !adv {
			return unsupported()
		}
		text, err := ac.MCPResourceRead(pstr(p, "server"), pstr(p, "uri"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"text": text}, nil
	case "mcp/prompt_list":
		var list []map[string]any
		if adv {
			list = ac.MCPPromptList(pstr(p, "server"))
		}
		return map[string]any{"prompts": list}, nil
	case "mcp/prompt_get":
		if !adv {
			return unsupported()
		}
		text, err := ac.MCPPromptGet(pstr(p, "server"), pstr(p, "name"), pstr(p, "args", "args_json"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"text": text}, nil
	default:
		return unknownMethod(req.Method)
	}
}
