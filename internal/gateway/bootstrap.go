package gateway

import (
	"crypto/subtle"

	"nekomata/api"
)

// Per-boot loopback UI token (Plan 04 §4 / Plan 16 §3, M5 Keystore custody).
//
// When the Core is launched by the Android UI, the UI owns the Keystore and
// pushes secrets over loopback via provider/setSecret. The per-boot token,
// delivered to both sides out-of-band (CoreService Intent extra to the UI,
// process environment to the Core), authenticates the loopback UI at
// initialize so a foreign loopback process cannot impersonate it and push
// secrets. Desktop default is empty (check disabled, zero behavior change).
//
// Properties enforced (and tested):
//
//   - fail closed: with a token configured, no method runs before an
//     initialize carrying the exact token (constant-time compare);
//   - bearer-agnostic: enforced in Dispatch, so TCP/WS/Noise/relay/stdio
//     share one gate;
//   - per-connection state: each connID must present the token; it is
//     forgotten on RemoveConn (reconnect re-presents);
//   - never logged: initialize params carrying the token are excluded from
//     the audit record (see Dispatch) and obs.Redact masks the key
//     anywhere else; error strings never echo the value.
func (s *Server) SetBootstrapToken(tok string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bootstrapToken = tok
	if s.bootstrapped == nil {
		s.bootstrapped = map[string]bool{}
	}
}

// checkBootstrap gates one dispatch. Nil means proceed.
func (s *Server) checkBootstrap(connID string, req api.Request) *api.RPCError {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bootstrapToken == "" {
		return nil
	}
	if req.Method == "initialize" {
		got := pstr(params(req), "bootstrap_token")
		if got == "" {
			return api.NewError(api.CodeAuth, "bootstrap token required", "auth", false)
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.bootstrapToken)) != 1 {
			return api.NewError(api.CodeAuth, "bootstrap token rejected", "auth", false)
		}
		if s.bootstrapped == nil {
			s.bootstrapped = map[string]bool{}
		}
		s.bootstrapped[connID] = true
		return nil
	}
	if !s.bootstrapped[connID] {
		return api.NewError(api.CodeAuth, "bootstrap token required", "auth", false)
	}
	return nil
}
