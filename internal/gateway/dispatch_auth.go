package gateway

import (
	"context"
	"encoding/base64"
	"runtime"

	"nekomata/api"
)

// dispatchAuth owns the auth slice of the NMP method table. Scope and auth
// checks happen earlier in Dispatch; this function only routes methods.
func (s *Server) dispatchAuth(ctx context.Context, connID string, req api.Request, p map[string]any, ac api.AdvancedCore, adv bool) (any, *api.RPCError) {
	switch req.Method {
	case "initialize":
		return api.InitializeResult{
			Protocol: api.Protocol,
			Server:   api.ServerInfo{Version: s.Version, Platform: runtime.GOOS + "/" + runtime.GOARCH},
			Capabilities: api.SrvCaps{
				Sandbox: s.Sandbox, Executors: []string{"local"}, Features: s.Features,
			},
			Limits: api.DefaultLimits(),
		}, nil
	case "authenticate/challenge":
		if s.Pair == nil {
			return nil, api.NewError(api.CodeAuth, "pairing unavailable", "auth", false)
		}
		nonce, at, err := s.Pair.Challenge(pstr(p, "device_id"))
		if err != nil {
			return nil, api.NewError(api.CodeAuth, err.Error(), "auth", false)
		}
		return map[string]any{"nonce": nonce, "server_time": at}, nil
	case "authenticate":
		if s.Pair == nil {
			return nil, api.NewError(api.CodeAuth, "pairing unavailable", "auth", false)
		}
		sig, err := base64.RawURLEncoding.DecodeString(pstr(p, "signature"))
		if err != nil {
			return nil, api.NewError(api.CodeAuth, "bad signature encoding", "auth", false)
		}
		scopes, err := s.Pair.Authenticate(pstr(p, "device_id"), pstr(p, "nonce"), sig)
		if err != nil {
			return nil, api.NewError(api.CodeAuth, err.Error(), "auth", false)
		}
		sc := ScopeNone
		for _, name := range scopes {
			if rank(Scope(name)) > rank(sc) {
				sc = Scope(name)
			}
		}
		s.SetScope(connID, sc)
		return map[string]any{"scopes": scopes, "server_time": s.Now()}, nil

	default:
		return unknownMethod(req.Method)
	}
}
