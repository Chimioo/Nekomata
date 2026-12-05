package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"nekomata/api"
	"nekomata/internal/gateway"
	"nekomata/internal/noise"
	"nekomata/internal/transport"
)

func runChat(args []string) {
	fs := flag.NewFlagSet("chat", flag.ExitOnError)
	endpoint := fs.String("endpoint", "", "core endpoint host:port or ws(s):// URL (empty = standalone in-process core)")
	project := fs.String("project", ".", "project directory (standalone mode)")
	fs.StringVar(project, "p", ".", "project directory (shorthand)")
	threadID := fs.String("thread", "", "existing thread id")
	fs.StringVar(threadID, "t", "", "existing thread id (shorthand)")
	noiseMode := fs.String("noise", "", "wrap the bearer in Noise E2E (xx|ik)")
	noisePeer := fs.String("noise-peer", "", "responder static pubkey, base64 (IK only)")
	auto := fs.Bool("auto", false, "auto-approve tool calls and trust workspace (standalone mode)")
	_ = fs.Parse(args)

	var fc frameConn
	var cleanup func()
	if *endpoint == "" {
		var err error
		fc, cleanup, err = startStandaloneChat(*project, *auto)
		if err != nil {
			fmt.Fprintln(os.Stderr, "chat:", err)
			os.Exit(1)
		}
	} else {
		var err error
		fc, err = dialChatConn(*endpoint, *noiseMode, *noisePeer)
		if err != nil {
			fmt.Fprintln(os.Stderr, "chat:", err)
			os.Exit(1)
		}
		cleanup = func() { _ = fc.Close() }
	}
	defer cleanup()

	c := &chatClient{conn: fc, pending: map[string]chan rpcReply{}}
	go c.eventLoop()

	if err := c.call("initialize", map[string]any{
		"protocol": api.Protocol,
		"client":   map[string]any{"name": "nekomata-cli", "version": api.BinVersion},
	}, nil); err != nil {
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
	if err := c.attachThread(tid); err != nil {
		fmt.Fprintln(os.Stderr, "chat thread/attach:", err)
		os.Exit(1)
	}

	fmt.Println("Nekomata chat. Type /help for commands, /quit to exit.")
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if c.hasPendingPrompt() {
			if c.handlePendingPrompt(line) {
				continue
			}
		}
		if strings.HasPrefix(line, "/") {
			if c.handleSlash(line) {
				return
			}
			continue
		}
		params := map[string]any{"thread_id": c.getThreadID(), "message": line}
		if pid, mod := c.getModel(); pid != "" {
			params["provider_id"] = pid
			if mod != "" {
				params["model"] = mod
			}
		}
		c.resetStream()
		if err := c.call("turn/start", params, nil); err != nil {
			fmt.Println("error:", err)
		}
	}
}

func startStandaloneChat(project string, auto bool) (frameConn, func(), error) {
	b, err := buildCore(project)
	if err != nil {
		return nil, nil, err
	}
	if auto {
		b.Svc.Trusted = true
		b.Rt.PermMode = "auto"
	}
	gw := gateway.New(b.Svc)
	if auto {
		b.Rt.Approver = autoApprover{}
	} else {
		b.Rt.Approver = &gatewayBroker{gw: gw, timeout: 5 * time.Minute}
	}
	b.Elicitor.Set(&gatewayElicitor{gw: gw})

	clientSide, serverSide := transport.NewInprocPair()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		_ = gw.ServeConn(ctx, "cli-chat", serverSide)
	}()
	cleanup := func() {
		cancel()
		_ = clientSide.Close()
		_ = serverSide.Close()
		_ = b.St.Close()
	}
	return clientSide, cleanup, nil
}

type rpcReply struct {
	result json.RawMessage
	err    *api.RPCError
}

type chatClient struct {
	conn            frameConn
	mu              sync.Mutex
	next            int
	pending         map[string]chan rpcReply
	threadID        string
	providerID      string
	model           string
	pendingApproval string
	pendingElicit   string
	streamed        bool
}

func (c *chatClient) getThreadID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.threadID
}

func (c *chatClient) setThreadID(id string) {
	c.mu.Lock()
	c.threadID = id
	c.mu.Unlock()
}

func (c *chatClient) getModel() (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.providerID, c.model
}

func (c *chatClient) setModel(pid, model string) {
	c.mu.Lock()
	c.providerID = pid
	c.model = model
	c.mu.Unlock()
}

func (c *chatClient) resetStream() {
	c.mu.Lock()
	c.streamed = false
	c.mu.Unlock()
}

func (c *chatClient) hasPendingPrompt() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pendingApproval != "" || c.pendingElicit != ""
}

func (c *chatClient) handlePendingPrompt(line string) bool {
	c.mu.Lock()
	apID := c.pendingApproval
	elID := c.pendingElicit
	if apID != "" {
		c.pendingApproval = ""
		c.mu.Unlock()
		dec := "deny"
		low := strings.ToLower(line)
		if low == "y" || low == "yes" || low == "allow" {
			dec = "allow"
		}
		if err := c.call("approval/respond", map[string]any{"approval_id": apID, "decision": dec}, nil); err != nil {
			fmt.Println("approval/respond error:", err)
		}
		return true
	}
	if elID != "" {
		c.pendingElicit = ""
		c.mu.Unlock()
		if err := c.call("elicit/respond", map[string]any{
			"elicit_id": elID,
			"result":    map[string]any{"answer": line},
		}, nil); err != nil {
			fmt.Println("elicit/respond error:", err)
		}
		return true
	}
	c.mu.Unlock()
	return false
}

func (c *chatClient) attachThread(tid string) error {
	var res struct {
		Thread api.Thread `json:"thread"`
		Items  []api.Item `json:"items"`
	}
	if err := c.call("thread/attach", map[string]any{"thread_id": tid, "after_seq": 0, "limit": 200}, &res); err != nil {
		return err
	}
	c.setThreadID(tid)
	if len(res.Items) > 0 {
		fmt.Printf("--- attached %s (%s, %d items) ---\n", tid, res.Thread.Title, len(res.Items))
	}
	return nil
}

func (c *chatClient) handleSlash(line string) bool {
	fields := strings.Fields(line)
	cmd := strings.ToLower(fields[0])
	arg := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
	tid := c.getThreadID()

	switch cmd {
	case "/quit", "/exit":
		return true
	case "/help":
		fmt.Println("Commands: /help /quit /interrupt /steer <msg> /compact [focus] /new [title] /threads /model [provider/model] /status")
	case "/interrupt":
		if err := c.call("turn/interrupt", map[string]any{"thread_id": tid}, nil); err != nil {
			fmt.Println("error:", err)
		}
	case "/steer":
		if arg == "" {
			fmt.Println("usage: /steer <message>")
			return false
		}
		if err := c.call("turn/steer", map[string]any{"thread_id": tid, "message": arg}, nil); err != nil {
			fmt.Println("error:", err)
		}
	case "/compact":
		if err := c.call("turn/compact", map[string]any{"thread_id": tid, "focus": arg}, nil); err != nil {
			fmt.Println("error:", err)
		} else {
			fmt.Println("[compacted]")
		}
	case "/new":
		title := arg
		if title == "" {
			title = "cli"
		}
		var res struct {
			ID string `json:"id"`
		}
		if err := c.call("thread/create", map[string]any{"project_id": "default", "title": title}, &res); err != nil {
			fmt.Println("error:", err)
			return false
		}
		if err := c.attachThread(res.ID); err != nil {
			fmt.Println("error:", err)
			return false
		}
		fmt.Println("thread:", res.ID)
	case "/threads":
		var res struct {
			Threads []api.Thread `json:"threads"`
		}
		if err := c.call("thread/list", map[string]any{"project_id": "default", "limit": 20}, &res); err != nil {
			fmt.Println("error:", err)
			return false
		}
		for _, th := range res.Threads {
			mark := " "
			if th.ID == tid {
				mark = "*"
			}
			fmt.Printf("%s %s  %s\n", mark, th.ID, th.Title)
		}
	case "/model":
		if arg == "" {
			var res struct {
				Providers []api.ProviderInfo `json:"providers"`
			}
			if err := c.call("provider/list", map[string]any{}, &res); err != nil {
				fmt.Println("error:", err)
				return false
			}
			for _, p := range res.Providers {
				fmt.Printf("%s: %s\n", p.ID, strings.Join(p.Models, ", "))
			}
			return false
		}
		parts := strings.SplitN(arg, "/", 2)
		if len(parts) == 2 {
			c.setModel(parts[0], parts[1])
		} else {
			c.setModel(parts[0], "")
		}
		pid, mod := c.getModel()
		fmt.Printf("active model: %s/%s\n", pid, mod)
	case "/status":
		pid, mod := c.getModel()
		if pid == "" {
			pid = "default"
		}
		fmt.Printf("thread=%s provider=%s model=%s\n", tid, pid, mod)
	default:
		fmt.Println("unknown command (type /help)")
	}
	return false
}

// frameConn is the minimal bearer the chat loop needs; plain TCP frames,
// inproc pipes, and Noise-encrypted bearers all satisfy it.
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
	ch := make(chan rpcReply, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	frame, err := transport.EncodeRequest(id, method, params)
	if err != nil {
		return err
	}
	if err := c.conn.SendFrame(frame); err != nil {
		return err
	}
	select {
	case rep := <-ch:
		if rep.err != nil {
			return fmt.Errorf("rpc %d (%s): %s", rep.err.Code, method, rep.err.Message)
		}
		if out != nil && len(rep.result) > 0 {
			return json.Unmarshal(rep.result, out)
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
				ch <- rpcReply{result: env.Result, err: env.Error}
			}
			continue
		}
		switch env.Method {
		case "item/delta":
			if kind, _ := env.Params["kind"].(string); kind == "reasoning" {
				continue
			}
			if s, ok := env.Params["delta"].(string); ok && s != "" {
				c.mu.Lock()
				c.streamed = true
				c.mu.Unlock()
				fmt.Print(s)
			}
		case "item/completed":
			if m, ok := env.Params["item"].(map[string]any); ok {
				kind, _ := m["kind"].(string)
				payload, _ := m["payload"].(map[string]any)
				switch kind {
				case "tool_call":
					name, _ := payload["name"].(string)
					fmt.Printf("\n[tool] %s\n", name)
				case "tool_result":
					name, _ := payload["name"].(string)
					okVal, _ := payload["ok"].(bool)
					status := "ok"
					if !okVal {
						status = "error"
					}
					fmt.Printf("[tool_result] %s (%s)\n", name, status)
				case "assistant_message":
					c.mu.Lock()
					already := c.streamed
					c.mu.Unlock()
					if !already {
						if t, _ := payload["text"].(string); t != "" {
							fmt.Print(t)
						}
					}
				}
			}
		case "turn/completed":
			c.resetStream()
			fmt.Println()
		case "turn/failed":
			c.resetStream()
			fmt.Printf("\n[turn failed] %v\n", env.Params["reason"])
		case "approval/request":
			c.mu.Lock()
			c.pendingApproval, _ = env.Params["approval_id"].(string)
			c.mu.Unlock()
			fmt.Printf("\n[approval] %v risk=%v — type y/n\n", env.Params["summary"], env.Params["risk"])
		case "elicit/request":
			c.mu.Lock()
			c.pendingElicit, _ = env.Params["elicit_id"].(string)
			c.mu.Unlock()
			fmt.Printf("\n[question] %v\n", env.Params["prompt"])
			if opts, ok := env.Params["options"].([]any); ok && len(opts) > 0 {
				fmt.Printf("options: %v\n", opts)
			}
		case "notification/message":
			fmt.Printf("\n[notice] %v\n", env.Params["text"])
		}
	}
}
