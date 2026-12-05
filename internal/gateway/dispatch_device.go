package gateway

import (
	"context"
	"encoding/base64"

	"nekomata/api"
)

// dispatchDevice owns the device slice of the NMP method table. Scope and auth
// checks happen earlier in Dispatch; this function only routes methods.
func (s *Server) dispatchDevice(ctx context.Context, connID string, req api.Request, p map[string]any, ac api.AdvancedCore, adv bool) (any, *api.RPCError) {
	switch req.Method {
	case "device/list":
		var list []map[string]any
		if adv {
			list = ac.DeviceList()
		}
		return map[string]any{"devices": list}, nil
	case "device/revoke":
		if !adv {
			return unsupported()
		}
		if err := ac.DeviceRevoke(pstr(p, "device_id")); err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true}, nil
	case "device/pair":
		if s.Pair == nil {
			return nil, api.NewError(api.CodeAuth, "pairing unavailable", "auth", false)
		}
		pub, err := base64.RawURLEncoding.DecodeString(pstr(p, "pubkey"))
		if err != nil {
			return nil, api.NewError(api.CodeBadParams, "bad pubkey", "invalid_config", false)
		}
		d, err := s.Pair.Confirm(pstr(p, "code"), pstr(p, "name"), pub, []string{"chat"})
		if err != nil {
			return nil, api.NewError(api.CodeAuth, err.Error(), "auth", false)
		}
		return map[string]any{"device_id": d.ID, "scopes": d.Scopes, "fingerprint": d.Fingerprint}, nil
	case "device/confirm":
		// Admin counterpart to device/pair (Plan 14 §2): redeems the same
		// single-use code but binds explicit scopes.
		if s.Pair == nil {
			return nil, api.NewError(api.CodeAuth, "pairing unavailable", "auth", false)
		}
		pub, err := base64.RawURLEncoding.DecodeString(pstr(p, "pubkey"))
		if err != nil {
			return nil, api.NewError(api.CodeBadParams, "bad pubkey", "invalid_config", false)
		}
		scopes := pstrs(p, "scopes")
		if len(scopes) == 0 {
			scopes = []string{"chat"}
		}
		d, err := s.Pair.Confirm(pstr(p, "code"), pstr(p, "name"), pub, scopes)
		if err != nil {
			return nil, api.NewError(api.CodeAuth, err.Error(), "auth", false)
		}
		return map[string]any{"device_id": d.ID, "scopes": d.Scopes, "fingerprint": d.Fingerprint}, nil
	default:
		return unknownMethod(req.Method)
	}
}
