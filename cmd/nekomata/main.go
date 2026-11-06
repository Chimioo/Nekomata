package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"nekomata/api"
	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/exec"
	"nekomata/internal/gateway"
	"nekomata/internal/noise"
	"nekomata/internal/obs"
	"nekomata/internal/perm"
	"nekomata/internal/relay"
	"nekomata/internal/skill"
	"nekomata/internal/transport"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("usage: nekomata <serve|chat|exec|pair|relay|doctor|export|import|sandbox-exec|version> ...")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "serve":
		runServe(os.Args[2:])
	case "chat":
		runChat(os.Args[2:])
	case "exec":
		runExec(os.Args[2:])
	case "pair":
		runPair(os.Args[2:])
	case "relay":
		runRelay(os.Args[2:])
	case "doctor":
		runDoctor(os.Args[2:])
	case "export":
		runExport(os.Args[2:])
	case "import":
		runImport(os.Args[2:])
	case "sandbox-exec":
		fmt.Println("sandbox-exec is internal (re-exec by serve only); refusing direct use")
		os.Exit(2)
	case "version":
		fmt.Println("nekomata " + api.BinVersion + " " + api.Protocol)
	default:
		fmt.Println("unknown command:", os.Args[1])
		os.Exit(2)
	}
}

func runExec(args []string) {
	fs := flag.NewFlagSet("exec", flag.ExitOnError)
	project := fs.String("project", ".", "project directory")
	message := fs.String("message", "", "message to send")
	providerID := fs.String("provider", "", "provider id")
	model := fs.String("model", "", "model")
	_ = fs.Parse(args)
	if *message == "" {
		fmt.Fprintln(os.Stderr, "exec: --message is required")
		os.Exit(2)
	}
	b, err := buildCore(*project)
	if err != nil {
		fmt.Fprintln(os.Stderr, "exec:", err)
		os.Exit(1)
	}
	defer b.St.Close()
	pid, modelID := *providerID, *model
	if pid == "" {
		list := b.Svc.ProviderList()
		if len(list) == 0 {
			fmt.Fprintln(os.Stderr, "exec: no providers configured")
			os.Exit(1)
		}
		pid = list[0].ID
		if len(list[0].Models) > 0 {
			modelID = list[0].Models[0]
		}
	}
	th, err := b.Svc.CreateThread("default", "exec")
	if err != nil {
		fmt.Fprintln(os.Stderr, "exec:", err)
		os.Exit(1)
	}
	turnID, err := b.Svc.StartTurn(th.ID, *message, pid, modelID)
	if err != nil {
		fmt.Fprintln(os.Stderr, "exec:", err)
		os.Exit(1)
	}
	_, items, _ := b.Svc.ReadThread(th.ID, 0, 2000)
	fmt.Printf("turn=%s items=%d\n", turnID, len(items))
	for _, it := range items {
		switch it.Kind {
		case domain.KindAssistantMessage, domain.KindToolResult, domain.KindNotice:
			if t, ok := it.Payload["text"].(string); ok && t != "" {
				fmt.Printf("[%s] %s\n", it.Kind, t)
			}
		}
	}
}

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
			if !b.Svc.Trusted {
				continue
			}
			b.Rt.PermMode = cfg.Permissions.Mode
			b.Rt.PermRules = []perm.Rule{{Allow: cfg.Permissions.Allow, Ask: cfg.Permissions.Ask, Deny: cfg.Permissions.Deny}}
			if b.Mem != nil {
				b.Mem.SetEnabled(cfg.Memory.Enabled)
			}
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

func runChat(args []string) {
	fs := flag.NewFlagSet("chat", flag.ExitOnError)
	endpoint := fs.String("endpoint", "127.0.0.1:7788", "core endpoint host:port or ws(s):// URL")
	threadID := fs.String("thread", "", "existing thread id")
	noiseMode := fs.String("noise", "", "wrap the bearer in Noise E2E (xx|ik)")
	noisePeer := fs.String("noise-peer", "", "responder static pubkey, base64 (IK only)")
	_ = fs.Parse(args)
	fc, err := dialChatConn(*endpoint, *noiseMode, *noisePeer)
	if err != nil {
		fmt.Fprintln(os.Stderr, "chat:", err)
		os.Exit(1)
	}
	defer fc.Close()
	c := &chatClient{conn: fc, pending: map[string]chan json.RawMessage{}}
	if err := c.call("initialize", map[string]any{"protocol": api.Protocol, "client": map[string]any{"name": "nekomata-cli", "version": api.BinVersion}}, nil); err != nil {
		fmt.Fprintln(os.Stderr, "chat initialize:", err)
		os.Exit(1)
	}
	tid := *threadID
	if tid == "" {
		var res struct {
			ID string `json:"id"`
		}
		if err := c.call("thread/create", map[string]any{"project_id": "default", "title": "cli"}, &res); err != nil {
			fmt.Fprintln(os.Stderr, "chat thread/create:", err)
			os.Exit(1)
		}
		tid = res.ID
		fmt.Println("thread:", tid)
	}
	c.threadID = tid
	go c.eventLoop()
	fmt.Println("Nekomata chat. /quit to exit. Type a message.")
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "/") {
			switch line {
			case "/quit", "/exit":
				return
			case "/interrupt":
				_ = c.call("turn/interrupt", map[string]any{"thread_id": tid}, nil)
			case "/help":
				fmt.Println("/quit /interrupt /help")
			default:
				fmt.Println("unknown command")
			}
			continue
		}
		if c.pendingApproval != "" {
			dec := "deny"
			if line == "y" || line == "yes" {
				dec = "allow"
			}
			_ = c.call("approval/respond", map[string]any{"approval_id": c.pendingApproval, "decision": dec}, nil)
			c.pendingApproval = ""
			continue
		}
		if err := c.call("turn/start", map[string]any{"thread_id": tid, "message": line}, nil); err != nil {
			fmt.Println("error:", err)
		}
	}
}

type chatClient struct {
	conn            frameConn
	mu              sync.Mutex
	next            int
	pending         map[string]chan json.RawMessage
	threadID        string
	pendingApproval string
}

// frameConn is the minimal bearer the chat loop needs; plain TCP frames and
// Noise-encrypted bearers both satisfy it.
type frameConn interface {
	SendFrame([]byte) error
	RecvFrame() ([]byte, error)
	Close() error
}

// dialChatConn opens the chat bearer, optionally upgrading to Noise E2E.
// The initiator static is always ephemeral; IK additionally requires the
// responder's base64 static key. Endpoints may be host:port (TCP) or
// ws(s):// URLs (WebSocket, same framing as `serve --ws`).
func dialChatConn(endpoint, mode, peerKey string) (frameConn, error) {
	var fc transport.Peer
	var err error
	if strings.HasPrefix(endpoint, "ws://") || strings.HasPrefix(endpoint, "wss://") {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		fc, err = transport.DialWS(ctx, endpoint, nil)
	} else {
		fc, err = transport.DialTCP(endpoint)
	}
	if err != nil {
		return nil, err
	}
	if mode == "" {
		return fc, nil
	}
	var role transport.NoiseRole
	var peer []byte
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "xx":
		role = transport.RoleXXInitiator
	case "ik":
		role = transport.RoleIKInitiator
		if peerKey == "" {
			_ = fc.Close()
			return nil, fmt.Errorf("chat: --noise ik requires --noise-peer")
		}
		peer, err = base64.StdEncoding.DecodeString(strings.TrimSpace(peerKey))
		if err != nil || len(peer) != 32 {
			if peer, err = base64.RawStdEncoding.DecodeString(strings.TrimSpace(peerKey)); err != nil || len(peer) != 32 {
				_ = fc.Close()
				return nil, fmt.Errorf("chat: --noise-peer must be base64 of 32 bytes")
			}
		}
	default:
		_ = fc.Close()
		return nil, fmt.Errorf("chat: --noise must be xx|ik, got %q", mode)
	}
	static, err := noise.GenerateKeypair()
	if err != nil {
		_ = fc.Close()
		return nil, err
	}
	nc, err := transport.ShakeHands(fc, role, static, peer)
	if err != nil {
		_ = fc.Close()
		return nil, err
	}
	return nc, nil
}

func (c *chatClient) call(method string, params map[string]any, out any) error {
	c.mu.Lock()
	c.next++
	id := fmt.Sprintf("req-%d", c.next)
	ch := make(chan json.RawMessage, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	frame, err := transport.EncodeRequest(id, method, params)
	if err != nil {
		return err
	}
	if err := c.conn.SendFrame(frame); err != nil {
		return err
	}
	select {
	case raw := <-ch:
		delete(c.pending, id)
		if out != nil {
			return json.Unmarshal(raw, out)
		}
		return nil
	case <-time.After(30 * time.Second):
		return fmt.Errorf("timeout waiting for %s", method)
	}
}

func (c *chatClient) eventLoop() {
	for {
		line, err := c.conn.RecvFrame()
		if err != nil {
			return
		}
		var env struct {
			ID     string          `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *api.RPCError   `json:"error"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		if json.Unmarshal(line, &env) != nil {
			continue
		}
		if env.ID != "" {
			c.mu.Lock()
			ch := c.pending[env.ID]
			c.mu.Unlock()
			if ch != nil {
				if env.Error != nil {
					b, _ := json.Marshal(env.Error)
					ch <- b
				} else {
					ch <- env.Result
				}
			}
			continue
		}
		switch env.Method {
		case "item/delta":
			if s, ok := env.Params["delta"].(string); ok {
				fmt.Print(s)
			}
		case "item/completed":
			if m, ok := env.Params["item"].(map[string]any); ok {
				if kind, _ := m["kind"].(string); kind == "tool_result" {
					fmt.Printf("\n[tool_result] %v\n", m["payload"])
				}
			}
		case "turn/completed":
			fmt.Println()
		case "turn/failed":
			fmt.Printf("\n[turn failed] %v\n", env.Params["reason"])
		case "approval/request":
			c.pendingApproval, _ = env.Params["approval_id"].(string)
			fmt.Printf("\n[approval] %v risk=%v — type y/n\n", env.Params["summary"], env.Params["risk"])
		case "notification/message":
			fmt.Printf("\n[notice] %v\n", env.Params["text"])
		}
	}
}

func runPair(args []string) {
	fs := flag.NewFlagSet("pair", flag.ExitOnError)
	_ = fs.String("expires", "5m", "pair code lifetime")
	var addrs multiFlag
	fs.Var(&addrs, "addr", "advertised address (repeatable)")
	_ = fs.Parse(args)
	pm, err := gateway.NewPairManager("nekomata-core")
	if err != nil {
		fmt.Fprintln(os.Stderr, "pair init:", err)
		os.Exit(1)
	}
	a := []string(addrs)
	if len(a) == 0 {
		a = []string{"127.0.0.1:7788"}
	}
	qr, err := pm.Mint(a)
	if err != nil {
		fmt.Fprintln(os.Stderr, "pair mint:", err)
		os.Exit(1)
	}
	fmt.Println(gateway.QRJSON(qr))
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func runRelay(args []string) {
	fs := flag.NewFlagSet("relay", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:7799", "relay listen address")
	_ = fs.Parse(args)
	hub := &relayHub{
		conns:   map[string][]*transport.WSConn{},
		offline: relay.NewRouter(),
	}
	ln, err := transport.ListenWS(*listen)
	if err != nil {
		fmt.Fprintln(os.Stderr, "relay:", err)
		os.Exit(1)
	}
	if _, err := transport.ServeWS(ln, nil, hub.serve); err != nil {
		fmt.Fprintln(os.Stderr, "relay:", err)
		os.Exit(1)
	}
	fmt.Printf("nekomata relay: ws://%s/relay\n", *listen)
	select {}
}

type relayHub struct {
	mu      sync.Mutex
	conns   map[string][]*transport.WSConn
	offline *relay.Router
}

func (h *relayHub) serve(conn *transport.WSConn) {
	var coreID string
	for {
		frame, err := conn.RecvFrame()
		if err != nil {
			h.remove(coreID, conn)
			return
		}
		if coreID == "" {
			var reg struct {
				Type   string `json:"type"`
				CoreID string `json:"core_id"`
			}
			if json.Unmarshal(frame, &reg) == nil && reg.Type == "register" && reg.CoreID != "" {
				coreID = reg.CoreID
				h.add(coreID, conn)
				for _, pending := range h.offline.Pull(coreID) {
					_ = conn.SendFrame(pending)
				}
				continue
			}
			// Unregistered frames are refused (opaque relay still needs routing key).
			_ = conn.SendFrame([]byte(`{"type":"error","error":"register first"}`))
			continue
		}
		h.mu.Lock()
		peers := append([]*transport.WSConn(nil), h.conns[coreID]...)
		h.mu.Unlock()
		delivered := false
		for _, p := range peers {
			if p == conn {
				continue
			}
			if err := p.SendFrame(frame); err == nil {
				delivered = true
			}
		}
		if !delivered {
			_ = h.offline.Push(coreID, frame)
		}
	}
}

func (h *relayHub) add(coreID string, conn *transport.WSConn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.conns[coreID] = append(h.conns[coreID], conn)
}

func (h *relayHub) remove(coreID string, conn *transport.WSConn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	list := h.conns[coreID]
	for i, c := range list {
		if c == conn {
			h.conns[coreID] = append(list[:i], list[i+1:]...)
			break
		}
	}
}

func runDoctor(args []string) {
	fail := false
	report := func(c obs.DoctorCheck) {
		fmt.Printf("%s: %s %s\n", c.Name, c.Status, c.Detail)
		if c.Status == "fail" {
			fail = true
		}
	}
	for _, c := range obs.Doctor() {
		report(c)
	}
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	androidDir := fs.String("android", "", "run Android packaging preflight on DIR (e.g. nekomata/android)")
	_ = fs.Parse(args)
	if *androidDir != "" {
		for _, c := range obs.AndroidDoctor(*androidDir, api.BinVersion) {
			report(c)
		}
	}
	if fail {
		os.Exit(2)
	}
}

type exportRecord struct {
	Type   string          `json:"type"`
	Thread json.RawMessage `json:"thread,omitempty"`
	Item   json.RawMessage `json:"item,omitempty"`
	Blob   string          `json:"blob,omitempty"`
	Data   string          `json:"data,omitempty"`
}

func runExport(args []string) {
	fs := flag.NewFlagSet("export", flag.ExitOnError)
	threadID := fs.String("thread", "", "thread id")
	out := fs.String("out", "", "output JSONL file")
	withBlobs := fs.Bool("with-blobs", false, "include referenced blobs (base64)")
	_ = fs.Parse(args)
	if *threadID == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "export: --thread and --out required")
		os.Exit(2)
	}
	b, err := buildCore(".")
	if err != nil {
		fmt.Fprintln(os.Stderr, "export:", err)
		os.Exit(1)
	}
	defer b.St.Close()
	th, err := b.St.GetThread(context.Background(), *threadID)
	if err != nil {
		fmt.Fprintln(os.Stderr, "export:", err)
		os.Exit(1)
	}
	items, err := b.St.ListItems(context.Background(), *threadID, 0, 4000)
	if err != nil {
		fmt.Fprintln(os.Stderr, "export:", err)
		os.Exit(1)
	}
	f, err := os.Create(*out)
	if err != nil {
		fmt.Fprintln(os.Stderr, "export:", err)
		os.Exit(1)
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	tb, _ := json.Marshal(th)
	_ = enc.Encode(exportRecord{Type: "thread", Thread: tb})
	blobSet := map[string]bool{}
	for _, it := range items {
		ib, _ := json.Marshal(it)
		_ = enc.Encode(exportRecord{Type: "item", Item: ib})
		for _, sha := range referencedBlobs(it.Payload) {
			blobSet[sha] = true
		}
	}
	if *withBlobs {
		for sha := range blobSet {
			p := filepath.Join(b.Home, "data", "blobs", sha[:2], sha[2:4], sha)
			raw, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			_ = enc.Encode(exportRecord{Type: "blob", Blob: sha, Data: base64.StdEncoding.EncodeToString(raw)})
		}
	}
	fmt.Printf("exported thread %s (%d items) -> %s\n", th.ID, len(items), *out)
}

func runImport(args []string) {
	fs := flag.NewFlagSet("import", flag.ExitOnError)
	in := fs.String("in", "", "input JSONL file")
	_ = fs.Parse(args)
	if *in == "" {
		fmt.Fprintln(os.Stderr, "import: --in required")
		os.Exit(2)
	}
	f, err := os.Open(*in)
	if err != nil {
		fmt.Fprintln(os.Stderr, "import:", err)
		os.Exit(1)
	}
	defer f.Close()
	b, err := buildCore(".")
	if err != nil {
		fmt.Fprintln(os.Stderr, "import:", err)
		os.Exit(1)
	}
	defer b.St.Close()
	ctx := context.Background()
	nt, err := b.Svc.CreateThread("default", "imported")
	if err != nil {
		fmt.Fprintln(os.Stderr, "import:", err)
		os.Exit(1)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 4*1024*1024), 4*1024*1024)
	n := 0
	for sc.Scan() {
		var rec exportRecord
		if json.Unmarshal(sc.Bytes(), &rec) != nil {
			continue
		}
		if rec.Type == "blob" && rec.Blob != "" {
			raw, err := base64.StdEncoding.DecodeString(rec.Data)
			if err != nil {
				continue
			}
			p := filepath.Join(b.Home, "data", "blobs", rec.Blob[:2], rec.Blob[2:4], rec.Blob)
			_ = os.MkdirAll(filepath.Dir(p), 0700)
			_ = os.WriteFile(p, raw, 0600)
			_ = b.St.UpsertBlob(ctx, rec.Blob, int64(len(raw)), "application/octet-stream")
			_ = b.St.BlobRef(ctx, rec.Blob, 1)
			continue
		}
		if rec.Type != "item" {
			continue
		}
		var it domain.Item
		if json.Unmarshal(rec.Item, &it) != nil {
			continue
		}
		it.ID = string(domain.NewID())
		it.ThreadID = nt.ID
		it.TurnID = nil
		it.Seq = 0
		it.SupersededBy = nil
		if _, err := b.St.AppendItem(ctx, it); err != nil {
			fmt.Fprintln(os.Stderr, "import item:", err)
			os.Exit(1)
		}
		n++
	}
	fmt.Printf("imported %d items into thread %s\n", n, nt.ID)
}

func referencedBlobs(payload map[string]any) []string {
	var out []string
	if atts, ok := payload["attachments"].([]any); ok {
		for _, a := range atts {
			if m, ok := a.(map[string]any); ok {
				if s, ok := m["blob"].(string); ok && s != "" {
					out = append(out, s)
					continue
				}
				if s, ok := m["sha256"].(string); ok && s != "" {
					out = append(out, s)
				}
			}
		}
	}
	if blobs, ok := payload["blobs"].([]any); ok {
		for _, b := range blobs {
			if s, ok := b.(string); ok && s != "" {
				out = append(out, s)
			}
		}
	}
	if s, ok := payload["blob"].(string); ok && s != "" {
		out = append(out, s)
	}
	return out
}
