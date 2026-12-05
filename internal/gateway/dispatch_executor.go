package gateway

import (
	"context"
	"runtime"
	"strings"
	"time"

	"nekomata/api"
)

// dispatchExecutor owns the executor slice of the NMP method table. Scope and auth
// checks happen earlier in Dispatch; this function only routes methods.
func (s *Server) dispatchExecutor(ctx context.Context, connID string, req api.Request, p map[string]any, ac api.AdvancedCore, adv bool) (any, *api.RPCError) {
	switch req.Method {
	case "executor/list":
		return map[string]any{"executors": []map[string]any{{
			"id": "local", "platform": map[string]any{"os": runtime.GOOS, "arch": runtime.GOARCH, "shell": "sh", "sandbox": s.Sandbox, "tools": []string{}},
		}}}, nil
	case "executor/run":
		// Remote execution surface, Plan 14 §5 option A-minimal (frozen):
		// only `executor/run` (+ `executor/list` for platform discovery);
		// files stay on the existing `fs/*`+`blob/*` methods (no dual
		// track). Opt-in via serve --executor-run: without LocalRun the
		// method is closed. Scope matrix already gates executor/* to
		// exec-proxy exclusive (admin implies all).
		if s.LocalRun == nil {
			return nil, api.NewError(api.CodeBadMethod, "executor/run not enabled (serve --executor-run)", "invalid_config", false)
		}
		command := pstr(p, "command")
		if strings.TrimSpace(command) == "" {
			return nil, api.NewError(api.CodeBadParams, "command is required", "invalid_config", false)
		}
		if len(command) > 1024*1024 {
			return nil, api.NewError(api.CodeBadParams, "command too large", "invalid_config", false)
		}
		var env []string
		if arr, ok := p["env"].([]any); ok {
			if len(arr) > 64 {
				return nil, api.NewError(api.CodeBadParams, "env exceeds 64 entries", "invalid_config", false)
			}
			for _, x := range arr {
				s, ok := x.(string)
				if !ok || len(s) > 4096 || !strings.Contains(s, "=") {
					return nil, api.NewError(api.CodeBadParams, "env must be K=V strings", "invalid_config", false)
				}
				env = append(env, s)
			}
		}
		timeout := time.Duration(pint(p, "timeout_ms")) * time.Millisecond
		if timeout <= 0 {
			timeout = 60 * time.Second
		}
		if timeout > 10*time.Minute {
			timeout = 10 * time.Minute
		}
		rctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		stdout, stderr, code, err := s.LocalRun(rctx, command, pstr(p, "cwd"), env, timeout)
		if err != nil {
			// A run that hits the deadline is a completed run with the
			// conventional 124 timeout status, not an RPC failure.
			if rctx.Err() == context.DeadlineExceeded {
				return map[string]any{"stdout": stdout, "stderr": stderr, "exit_code": 124}, nil
			}
			return nil, toRPC(err)
		}
		return map[string]any{"stdout": stdout, "stderr": stderr, "exit_code": code}, nil
	default:
		return unknownMethod(req.Method)
	}
}
