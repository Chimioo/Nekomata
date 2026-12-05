package gateway

import (
	"context"

	"nekomata/api"
)

// dispatchProvider owns the provider slice of the NMP method table. Scope and auth
// checks happen earlier in Dispatch; this function only routes methods.
func (s *Server) dispatchProvider(ctx context.Context, connID string, req api.Request, p map[string]any, ac api.AdvancedCore, adv bool) (any, *api.RPCError) {
	switch req.Method {
	case "provider/list", "provider/models":
		var list []api.ProviderInfo
		if adv {
			list = ac.ProviderList()
		}
		return map[string]any{"providers": list}, nil
	case "provider/test":
		if !adv {
			return unsupported()
		}
		res, err := ac.ProviderTest(pstr(p, "provider_id", "providerId"), pstr(p, "model"))
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil
	case "provider/setSecret":
		if !adv {
			return unsupported()
		}
		if err := ac.ProviderSetSecret(pstr(p, "name"), pstr(p, "value"), pbool(p, "persist")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "provider/save":
		if !adv {
			return unsupported()
		}
		ver, err := ac.ProviderSave(pstr(p, "provider_id", "providerId"), pmap(p, "config"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"version": ver}, nil
	case "provider/delete":
		if !adv {
			return unsupported()
		}
		ver, err := ac.ProviderDelete(pstr(p, "provider_id", "providerId"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true, "version": ver}, nil
	case "provider/fetchModels":
		if !adv {
			return unsupported()
		}
		allowPrivate := true
		if v, ok := p["allow_private_network"].(bool); ok {
			allowPrivate = v
		} else if v, ok := p["unsafe_override"].(bool); ok {
			allowPrivate = v
		}
		if ext, ok := ac.(interface {
			ProviderFetchModelsWithOpts(providerID, baseURL, apiKey, apiType string, allowPrivate bool) (map[string]any, error)
		}); ok {
			res, err := ext.ProviderFetchModelsWithOpts(
				pstr(p, "provider_id", "providerId"),
				pstr(p, "base_url", "baseUrl"),
				pstr(p, "api_key", "apiKey"),
				pstr(p, "api_type", "apiType"),
				allowPrivate,
			)
			if err != nil {
				return nil, toRPC(err)
			}
			return res, nil
		}
		res, err := ac.ProviderFetchModels(
			pstr(p, "provider_id", "providerId"),
			pstr(p, "base_url", "baseUrl"),
			pstr(p, "api_key", "apiKey"),
			pstr(p, "api_type", "apiType"),
		)
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil

	default:
		return unknownMethod(req.Method)
	}
}
