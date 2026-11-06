package exec

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nekomata/api"
	"nekomata/internal/noise"
	"nekomata/internal/transport"
)

// RemoteExecutor runs commands on another Core over NMP (Plan 14 §5 P3,
// option A-minimal freeze: `executor/run` for shell, `executor/list` for
// platform discovery; files stay on `fs/*`+`blob/*`).
//
// The remote side must opt in (serve --executor-run); the dialing side
// authenticates as the bearer requires (loopback admin by default,
// challenge/pairing or Noise for remote links, per-boot bootstrap token
// where the M5 custody applies). Policy (approval, sandbox, path rules)
// stays on the dialing side: the tool layer asks before calling Run, the
// same as for LocalExecutor.
type RemoteExecutor struct {
	id   string
	peer transport.Peer
	mu   sync.Mutex // serializes request/response frames
	seq  atomic.Int64
}

// RemoteConfig dials one remote Core.
type RemoteConfig struct {
	// ID is this executor's local name (e.g. "phone").
	ID string
	// Addr is "host:port" (TCP line framing) or "ws://"/"wss://" (WebSocket).
	Addr string
	// Noise is "", "xx" or "ik" (M6 E2E over either bearer).
	Noise string
	// NoiseKey is the local 32-byte static seed; nil generates ephemeral.
	NoiseKey []byte
	// PeerStatic is the responder 32-byte static for ik.
	PeerStatic []byte
	// BootstrapToken is sent inside initialize when non-empty (M5 custody).
	BootstrapToken string
	// Timeout bounds dial+handshake+initialize; default 15s.
	Timeout time.Duration
}

// DialRemote connects, optionally handshakes Noise, and initializes.
func DialRemote(ctx context.Context, cfg RemoteConfig) (*RemoteExecutor, error) {
	if strings.TrimSpace(cfg.ID) == "" {
		return nil, fmt.Errorf("exec: remote id is required")
	}
	if strings.TrimSpace(cfg.Addr) == "" {
		return nil, fmt.Errorf("exec: remote addr is required")
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var peer transport.Peer
	if strings.HasPrefix(cfg.Addr, "ws://") || strings.HasPrefix(cfg.Addr, "wss://") {
		ws, err := transport.DialWS(dctx, cfg.Addr, nil)
		if err != nil {
			return nil, fmt.Errorf("exec: dial ws: %w", err)
		}
		peer = ws
	} else {
		// Honor dial timeout via goroutine: net dial has no ctx here.
		type res struct {
			fc  *transport.FrameConn
			err error
		}
		ch := make(chan res, 1)
		go func() {
			fc, err := transport.DialTCP(cfg.Addr)
			ch <- res{fc, err}
		}()
		select {
		case r := <-ch:
			if r.err != nil {
				return nil, fmt.Errorf("exec: dial tcp: %w", r.err)
			}
			peer = r.fc
		case <-dctx.Done():
			return nil, fmt.Errorf("exec: dial tcp: %w", dctx.Err())
		}
	}
	if mode := strings.ToLower(strings.TrimSpace(cfg.Noise)); mode != "" {
		var role transport.NoiseRole
		var peerStatic []byte
		switch mode {
		case "xx":
			role = transport.RoleXXInitiator
		case "ik":
			role = transport.RoleIKInitiator
			if len(cfg.PeerStatic) == 0 {
				_ = peer.Close()
				return nil, fmt.Errorf("exec: ik needs the responder static")
			}
			peerStatic = cfg.PeerStatic
		default:
			_ = peer.Close()
			return nil, fmt.Errorf("exec: noise must be xx|ik, got %q", cfg.Noise)
		}
		var local *noise.Keypair
		var err error
		if len(cfg.NoiseKey) > 0 {
			local, err = noise.KeypairFromSecret(cfg.NoiseKey)
		} else {
			local, err = noise.GenerateKeypair()
		}
		if err != nil {
			_ = peer.Close()
			return nil, fmt.Errorf("exec: noise static: %w", err)
		}
		nc, err := transport.ShakeHands(peer, role, local, peerStatic)
		if err != nil {
			_ = peer.Close()
			return nil, fmt.Errorf("exec: noise handshake: %w", err)
		}
		peer = nc
	}
	r := &RemoteExecutor{id: cfg.ID, peer: peer}
	init := map[string]any{
		"protocol":     api.Protocol,
		"client":       map[string]any{"name": "nekomata-exec-proxy", "version": api.BinVersion},
		"capabilities": map[string]any{},
	}
	if cfg.BootstrapToken != "" {
		init["bootstrap_token"] = cfg.BootstrapToken
	}
	if _, err := r.call(dctx, "initialize", init); err != nil {
		_ = peer.Close()
		return nil, fmt.Errorf("exec: initialize: %w", err)
	}
	return r, nil
}

func (r *RemoteExecutor) ID() string { return r.id }

// Platform resolves the remote machine via executor/list (the entry with
// id "local" describes the remote Core itself).
func (r *RemoteExecutor) Platform() PlatformInfo {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := r.call(ctx, "executor/list", map[string]any{})
	if err != nil {
		return PlatformInfo{}
	}
	m, _ := res.(map[string]any)
	arr, _ := m["executors"].([]any)
	for _, x := range arr {
		e, _ := x.(map[string]any)
		if e["id"] != "local" {
			continue
		}
		p, _ := e["platform"].(map[string]any)
		str := func(k string) string {
			s, _ := p[k].(string)
			return s
		}
		return PlatformInfo{OS: str("os"), Arch: str("arch"), Shell: str("shell"), Sandbox: str("sandbox")}
	}
	return PlatformInfo{}
}

// Run executes command on the remote Core (result mirrors LocalExecutor:
// deadline surfaces as exit 124 with partial output, never as RPC error).
func (r *RemoteExecutor) Run(ctx context.Context, command, cwd string, env []string, timeout time.Duration) (string, string, int, error) {
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ms := timeout.Milliseconds()
	res, err := r.call(ctx, "executor/run", map[string]any{
		"command": command, "cwd": cwd, "env": env, "timeout_ms": ms,
	})
	if err != nil {
		return "", "", 0, err
	}
	m, _ := res.(map[string]any)
	str := func(k string) string {
		s, _ := m[k].(string)
		return s
	}
	code := 0
	switch v := m["exit_code"].(type) {
	case float64:
		code = int(v)
	case int:
		code = v
	case int64:
		code = int(v)
	}
	return str("stdout"), str("stderr"), code, nil
}

// Close releases the bearer.
func (r *RemoteExecutor) Close() error { return r.peer.Close() }

// call performs one JSON-RPC round trip, serialized against concurrent Run.
func (r *RemoteExecutor) call(ctx context.Context, method string, params map[string]any) (any, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := fmt.Sprintf("exec-%d", r.seq.Add(1))
	frame, err := json.Marshal(api.Request{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if err != nil {
		return nil, err
	}
	type res struct {
		out []byte
		err error
	}
	wch := make(chan error, 1)
	go func() { wch <- r.peer.SendFrame(frame) }()
	select {
	case err := <-wch:
		if err != nil {
			return nil, err
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	rch := make(chan res, 1)
	go func() {
		out, err := r.peer.RecvFrame()
		rch <- res{out, err}
	}()
	var raw []byte
	select {
	case r := <-rch:
		if r.err != nil {
			return nil, r.err
		}
		raw = r.out
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	var resp api.Response
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("exec: bad frame: %w", err)
	}
	if resp.ID != id {
		return nil, fmt.Errorf("exec: id mismatch: %q", resp.ID)
	}
	if resp.Error != nil {
		kind := "internal"
		if resp.Error.Data != nil && resp.Error.Data.Kind != "" {
			kind = resp.Error.Data.Kind
		}
		return nil, fmt.Errorf("%s: %s", kind, resp.Error.Message)
	}
	return resp.Result, nil
}
