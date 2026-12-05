package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/exec"
	"nekomata/internal/gateway"
	"nekomata/internal/noise"
	"nekomata/internal/obs"
	"nekomata/internal/perm"
	"nekomata/internal/skill"
	"nekomata/internal/store"
	"nekomata/internal/transport"
)

func runServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	listen := fs.String("listen", "", "TCP listen address (default 127.0.0.1:7788)")
	uds := fs.String("uds", "", "unix-domain socket path")
	stdio := fs.Bool("stdio", false, "serve NMP over stdin/stdout")
	ws := fs.Bool("ws", false, "serve WebSocket instead of line-delimited TCP")
	tlsCert := fs.String("cert", "", "TLS certificate for --ws/--tls")
	tlsKey := fs.String("key", "", "TLS key")
	useTLS := fs.Bool("tls", false, "enable TLS")
	noiseMode := fs.String("noise", "", "wrap TCP/WS with Noise E2E (xx|ik)")
	noiseKey := fs.String("noise-key", "", "32-byte static key file (raw|base64|hex); generated per boot if absent (IK needs a stable file)")
	bootstrapToken := fs.String("bootstrap-token", "", "per-boot loopback UI token (M5 Keystore custody); env NEKOMATA_BOOTSTRAP_TOKEN fallback; empty disables")
	execRun := fs.Bool("executor-run", false, "opt into serving executor/run for NMP peers (Plan 14 P3, exec-proxy/admin only)")
	exitOnStdinClose := fs.Bool("exit-on-stdin-close", false, "exit when stdin reaches EOF (bundled UI parent lifecycle)")
	project := fs.String("project", ".", "project directory")
	_ = fs.Parse(args)

	b, err := buildCore(*project)
	if err != nil {
		fmt.Fprintln(os.Stderr, "serve:", err)
		os.Exit(1)
	}
	defer b.St.Close()

	addr := *listen
	if addr == "" && *uds == "" && !*stdio {
		addr = "127.0.0.1:7788"
	}
	remote := !isLoopback(addr)
	var gw *gateway.Server
	if remote {
		gw = gateway.NewRemote(b.Svc)
		pm, err := gateway.NewPairManager("nekomata-core")
		if err == nil {
			st := b.St
			pm.OnPersistDevice = func(d gateway.Device) {
				_ = st.UpsertDevice(context.Background(), store.Device{
					ID: d.ID, Name: d.Name, Pubkey: append([]byte(nil), d.PubKey...),
					Scopes:    append([]string(nil), d.Scopes...),
					CreatedAt: d.CreatedAt, LastSeen: d.LastSeen, Revoked: d.Revoked,
				})
			}
			pm.OnRevokeDevice = func(id string) {
				_ = st.RevokeDevice(context.Background(), id)
			}
			if list, err := st.ListDevices(context.Background()); err == nil {
				conv := make([]gateway.Device, 0, len(list))
				for _, sd := range list {
					conv = append(conv, gateway.Device{
						ID: sd.ID, Name: sd.Name, PubKey: append([]byte(nil), sd.Pubkey...),
						Scopes:    append([]string(nil), sd.Scopes...),
						CreatedAt: sd.CreatedAt, LastSeen: sd.LastSeen, Revoked: sd.Revoked,
					})
				}
				pm.LoadPersisted(conv)
			}
			gw.Pair = pm
		}
	} else {
		gw = gateway.New(b.Svc)
	}
	// M5 Keystore custody: the per-boot loopback UI token authenticates the
	// UI at initialize (see gateway/bootstrap.go). Flag wins, environment
	// falls back; the value itself is never logged.
	bootTok := resolveBootstrapToken(*bootstrapToken)
	gw.SetBootstrapToken(bootTok)
	if bootTok != "" {
		fmt.Fprintln(os.Stderr, "nekomata serve: bootstrap token set (per-boot, memory only)")
	}
	// P3 remote execution surface (Plan 14 §5 option A-minimal): closed
	// unless explicitly opted in; exec-proxy/admin scope still applies.
	if *execRun {
		gw.LocalRun = (&exec.LocalExecutor{}).Run
		fmt.Fprintln(os.Stderr, "nekomata serve: executor/run enabled")
	}
	b.Rt.Approver = &gatewayBroker{gw: gw, timeout: 5 * time.Minute}
	b.Elicitor.Set(&gatewayElicitor{gw: gw})
	auditPath := filepath.Join(b.Home, "logs", "audit.jsonl")
	_ = os.MkdirAll(filepath.Dir(auditPath), 0700)
	audit := obs.NewAudit(auditPath)
	gw.Audit = audit.Append

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	// Self-contained UI builds launch this process with a stdin pipe. If the
	// UI exits (even abruptly on Windows), the pipe closes and the Core shuts
	// down instead of lingering as an orphan on loopback.
	if *exitOnStdinClose {
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			stop()
		}()
	}

	// Expire tool approvals after the configured timeout (Plan 13 §4).
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				for _, id := range gw.Approvals().SweepExpires() {
					if ap, ok := gw.Approvals().Get(id); ok {
						gw.PublishEvent(ap.ThreadID, "approval/resolved", map[string]any{
							"approval_id": id, "decision": "expired", "winner_device": "",
						})
					}
				}
			}
		}
	}()

	// Hot reload: skills and config take effect at the next Turn boundary.
	go watchSkills(ctx, b)
	go func() {
		for range b.Cfg.Watch(ctx) {
			cfg := b.Cfg.Read()
			// Keep the mode/rules that ApproveTrust will restore even while
			// the workspace is still read-only, so a settings edit is not
			// lost when the user confirms trust later.
			b.Svc.ConfiguredPermMode = cfg.Permissions.Mode
			b.Rt.PermRules = []perm.Rule{{Allow: cfg.Permissions.Allow, Ask: cfg.Permissions.Ask, Deny: cfg.Permissions.Deny}}
			if !b.Svc.Trusted {
				continue
			}
			b.Rt.PermMode = cfg.Permissions.Mode
			if b.Mem != nil {
				b.Mem.SetEnabled(cfg.Memory.Enabled)
			}
			// Providers hot-reload: file edits (UI provider/save|delete or
			// manual TOML) rebuild the hub without a Core restart.
			_ = b.Svc.SyncProviders()
		}
	}()

	// Noise E2E for direct and relayed bearers (M6). The static identity is
	// shared by every Noise session of this process lifetime.
	var noiseRole transport.NoiseRole
	var noiseStatic *noise.Keypair
	useNoise := *noiseMode != ""
	if useNoise {
		role, err := parseNoiseMode(*noiseMode)
		if err != nil {
			fmt.Fprintln(os.Stderr, "serve:", err)
			os.Exit(1)
		}
		noiseRole = role
		static, generated, err := loadNoiseStatic(*noiseKey)
		if err != nil {
			fmt.Fprintln(os.Stderr, "serve:", err)
			os.Exit(1)
		}
		noiseStatic = static
		kind := "ephemeral (IK clients must re-fetch on restart)"
		if !generated {
			kind = "from --noise-key"
		}
		fmt.Fprintf(os.Stderr, "nekomata serve: noise static pubkey=%s (%s)\n", base64.StdEncoding.EncodeToString(noiseStatic.Pub.Bytes()), kind)
	}

	// Outbound relay attach: Core dials the relay as a WS client and forwards
	// opaque NMP frames addressed by core_id (Plan 14 §4).
	if relayURL := b.Cfg.Read().Server.Relay; relayURL != "" {
		coreID := b.Cfg.Read().Server.RelayID
		if coreID == "" {
			coreID = "nekomata-core"
		}
		go func() {
			for {
				ws, err := transport.DialWS(ctx, relayURL, nil)
				if err == nil {
					reg, _ := json.Marshal(map[string]any{"type": "register", "core_id": coreID, "role": "core"})
					if ws.SendFrame(reg) == nil {
						fmt.Println("nekomata serve: relay attached core_id=" + coreID)
						if useNoise {
							_ = gw.ServeNoiseConn(ctx, "relay:"+coreID, ws, noiseRole, noiseStatic, nil)
						} else {
							_ = gw.ServeConn(ctx, "relay:"+coreID, ws)
						}
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(3 * time.Second):
				}
			}
		}()
	}
	var tlsCfg *tls.Config
	if *useTLS || *tlsCert != "" {
		if *tlsCert == "" || *tlsKey == "" {
			fmt.Fprintln(os.Stderr, "serve: --tls requires --cert and --key")
			os.Exit(1)
		}
		cert, err := tls.LoadX509KeyPair(*tlsCert, *tlsKey)
		if err != nil {
			fmt.Fprintln(os.Stderr, "serve:", err)
			os.Exit(1)
		}
		tlsCfg = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	}

	switch {
	case *stdio:
		fmt.Fprintln(os.Stderr, "nekomata serve: stdio")
		_ = gw.ServeConn(ctx, "stdio", transport.NewStdio(os.Stdin, os.Stdout))
	case *uds != "":
		ln, err := transport.ListenUDS(*uds)
		if err != nil {
			fmt.Fprintln(os.Stderr, "serve:", err)
			os.Exit(1)
		}
		fmt.Printf("nekomata serve: uds=%s\n", *uds)
		transport.ServeListener(ln, "uds", func(fc *transport.FrameConn) {
			_ = gw.ServeConn(ctx, string(domain.NewID()), fc)
		})
		<-ctx.Done()
	case *ws:
		ln, err := transport.ListenWS(addr)
		if err != nil {
			fmt.Fprintln(os.Stderr, "serve:", err)
			os.Exit(1)
		}
		_, err = transport.ServeWS(ln, tlsCfg, func(conn *transport.WSConn) {
			if !useNoise {
				_ = gw.ServeConn(ctx, string(domain.NewID()), conn)
				return
			}
			_ = gw.ServeNoiseConn(ctx, string(domain.NewID()), conn, noiseRole, noiseStatic, nil)
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, "serve:", err)
			os.Exit(1)
		}
		fmt.Printf("nekomata serve: ws://%s\n", addr)
		<-ctx.Done()
	default:
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			fmt.Fprintln(os.Stderr, "serve:", err)
			os.Exit(1)
		}
		if tlsCfg != nil {
			ln = tls.NewListener(ln, tlsCfg)
		}
		fmt.Printf("nekomata serve: tcp=%s\n", ln.Addr().String())
		transport.ServeListener(ln, "tcp", func(fc *transport.FrameConn) {
			if !useNoise {
				_ = gw.ServeConn(ctx, string(domain.NewID()), fc)
				return
			}
			_ = gw.ServeNoiseConn(ctx, string(domain.NewID()), fc, noiseRole, noiseStatic, nil)
		})
		<-ctx.Done()
	}
	_ = b.St.Checkpoint(context.Background())
	if n, err := b.St.BlobGC(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "serve: blob gc:", err)
	} else if n > 0 {
		fmt.Fprintln(os.Stderr, "serve: blob gc removed", n)
	}
}

// resolveBootstrapToken implements the --bootstrap-token /
// NEKOMATA_BOOTSTRAP_TOKEN precedence (Plan 16 §3, M5 UI custody):
// explicit flag wins, trimmed environment falls back, empty disables.
func resolveBootstrapToken(flagVal string) string {
	if strings.TrimSpace(flagVal) != "" {
		return strings.TrimSpace(flagVal)
	}
	return strings.TrimSpace(os.Getenv("NEKOMATA_BOOTSTRAP_TOKEN"))
}

// parseNoiseMode maps --noise to a responder role (Plan M6: only responder
// roles are served; initiators dial with the matching role).
func parseNoiseMode(mode string) (transport.NoiseRole, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "xx":
		return transport.RoleXXResponder, nil
	case "ik":
		return transport.RoleIKResponder, nil
	default:
		return transport.RoleXXResponder, fmt.Errorf("serve: --noise must be xx|ik, got %q", mode)
	}
}

// loadNoiseStatic reads a 32-byte static key from path. Accepted layouts,
// in order: exactly 32 raw bytes; 32 raw bytes plus one trailing newline;
// base64 (padded or raw) or hex text. Empty path generates an ephemeral key
// and reports generated=true; callers log the pubkey for pinning.
func loadNoiseStatic(path string) (static *noise.Keypair, generated bool, err error) {
	if path == "" {
		k, err := noise.GenerateKeypair()
		return k, true, err
	}
	if fi, serr := os.Stat(path); serr == nil && runtime.GOOS != "windows" {
		if perm := fi.Mode().Perm(); perm&0077 != 0 {
			return nil, false, fmt.Errorf("serve: --noise-key %q is group/world-accessible (%04o); chmod 0600", path, perm)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false, fmt.Errorf("serve: --noise-key: %w", err)
	}
	body := bytes.TrimSuffix(raw, []byte("\n"))
	body = bytes.TrimSuffix(body, []byte("\r"))
	var key []byte
	switch {
	case len(body) == 32:
		key = body
	default:
		s := strings.TrimSpace(string(body))
		if decoded, derr := base64.StdEncoding.DecodeString(s); derr == nil && len(decoded) == 32 {
			key = decoded
		} else if decoded, derr := base64.RawStdEncoding.DecodeString(s); derr == nil && len(decoded) == 32 {
			key = decoded
		} else if decoded, derr := hex.DecodeString(s); derr == nil && len(decoded) == 32 {
			key = decoded
		} else {
			return nil, false, fmt.Errorf("serve: --noise-key: want 32 raw bytes, base64 or hex")
		}
	}
	kp, err := noise.KeypairFromSecret(key)
	if err != nil {
		return nil, false, fmt.Errorf("serve: --noise-key: %w", err)
	}
	return kp, false, nil
}

func isLoopback(addr string) bool {
	if addr == "" {
		return true
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if host == "" || host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// gatewayBroker bridges Runtime approvals to gateway UI events.
type gatewayBroker struct {
	gw      *gateway.Server
	timeout time.Duration
}

func (b *gatewayBroker) RequestApproval(ctx context.Context, threadID, toolName string, req map[string]any) (bool, error) {
	if b.gw == nil {
		return false, nil
	}
	id := b.gw.Approvals().Request(threadID, toolName, "tool", req)
	b.gw.PublishEvent(threadID, "approval/request", map[string]any{
		"approval_id": id, "thread_id": threadID, "tool": toolName,
		"summary": req["summary"], "risk": req["risk"], "diff": req["diff"],
	})
	timeout := b.timeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			b.gw.Approvals().Respond(id, false, "server", nil)
			return false, ctx.Err()
		case <-deadline.C:
			b.gw.Approvals().Respond(id, false, "server", nil)
			return false, nil
		case <-tick.C:
			ap, ok := b.gw.Approvals().Get(id)
			if !ok {
				return false, nil
			}
			if ap.Status == "approved" {
				return true, nil
			}
			if ap.Status == "denied" || ap.Status == "expired" {
				return false, nil
			}
		}
	}
}

// gatewayElicitor bridges ask_user to elicit/request UI events.
type gatewayElicitor struct{ gw *gateway.Server }

func (e *gatewayElicitor) Ask(ctx context.Context, prompt string, options []string) (string, error) {
	if e.gw == nil {
		return "", fmt.Errorf("no gateway")
	}
	schema := map[string]any{"type": "object", "properties": map[string]any{"answer": map[string]any{"type": "string"}}}
	if len(options) > 0 {
		schema["options"] = options
	}
	id := e.gw.Approvals().ElicitRequest("", schema, prompt)
	e.gw.PublishEvent("", "elicit/request", map[string]any{
		"elicit_id": id, "thread_id": "", "schema": schema, "prompt": prompt,
	})
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			e.gw.Approvals().ElicitCancelID(id)
			return "", ctx.Err()
		case <-tick.C:
			el, ok := e.gw.Approvals().GetElicit(id)
			if !ok {
				return "", fmt.Errorf("elicitation lost")
			}
			if el.Status == "answered" {
				if v, ok := el.Response["answer"].(string); ok {
					return v, nil
				}
				if v, ok := el.Response["result"].(string); ok {
					return v, nil
				}
				b, _ := json.Marshal(el.Response)
				return string(b), nil
			}
			if el.Status == "cancelled" {
				return "", fmt.Errorf("elicitation cancelled")
			}
		}
	}
}

func watchSkills(ctx context.Context, b *coreBuild) {
	sig := skillSignature(b.Skills)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			next := skill.Discover(b.SkillRoots)
			nextSig := skillSignature(next)
			if nextSig == sig {
				continue
			}
			var entries []ctxeng.SkillEntry
			for _, sk := range next {
				if !sk.Broken {
					entries = append(entries, ctxeng.SkillEntry{Name: sk.Name, Description: sk.Description, Path: sk.Path})
				}
			}
			b.Eng.SetSkills(entries)
			b.Svc.RefreshSkills(next)
			sig = nextSig
		}
	}
}

func skillSignature(list []skill.Skill) string {
	var b strings.Builder
	for _, s := range list {
		b.WriteString(s.Name)
		b.WriteByte(0)
		b.WriteString(s.Description)
		b.WriteByte(0)
		b.WriteString(s.Path)
		b.WriteByte(0)
	}
	return b.String()
}
