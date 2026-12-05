package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"

	"nekomata/internal/relay"
	"nekomata/internal/transport"
)

func runRelay(args []string) {
	fs := flag.NewFlagSet("relay", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:7799", "relay listen address")
	token := fs.String("token", "", "shared relay token (env NEKOMATA_RELAY_TOKEN fallback; empty = open for loopback use)")
	_ = fs.Parse(args)
	tok := strings.TrimSpace(*token)
	if tok == "" {
		tok = strings.TrimSpace(os.Getenv("NEKOMATA_RELAY_TOKEN"))
	}
	hub := &relayHub{
		conns:   map[string][]*transport.WSConn{},
		owners:  map[string]*transport.WSConn{},
		offline: relay.NewRouter(),
		token:   tok,
	}
	if tok != "" {
		fmt.Fprintln(os.Stderr, "nekomata relay: token auth enabled")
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
	owners  map[string]*transport.WSConn // core_id -> claiming core connection
	offline *relay.Router
	token   string // shared secret; empty = open (loopback default)
}

func (h *relayHub) checkToken(tok string) bool {
	if h.token == "" {
		return true
	}
	return tok != "" && tok == h.token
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
				Role   string `json:"role"`
				Token  string `json:"token"`
			}
			if json.Unmarshal(frame, &reg) == nil && reg.Type == "register" && reg.CoreID != "" {
				if !h.checkToken(reg.Token) {
					_ = conn.SendFrame([]byte(`{"type":"error","error":"bad relay token"}`))
					continue
				}
				if reg.Role == "core" && !h.claimOwner(reg.CoreID, conn) {
					_ = conn.SendFrame([]byte(`{"type":"error","error":"core_id already claimed"}`))
					continue
				}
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

// claimOwner grants the first core-role connection exclusive ownership of
// coreID; later core-role claimants are rejected so one peer cannot hijack
// another core's room. UI roles never own.
func (h *relayHub) claimOwner(coreID string, conn *transport.WSConn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.owners == nil {
		h.owners = map[string]*transport.WSConn{}
	}
	if owner, ok := h.owners[coreID]; ok && owner != conn {
		return false
	}
	h.owners[coreID] = conn
	return true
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
	if h.owners[coreID] == conn {
		delete(h.owners, coreID)
	}
}
