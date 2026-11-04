package main

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"nekomata/api"
	"nekomata/internal/gateway"
	"nekomata/internal/noise"
	"nekomata/internal/relay"
	"nekomata/internal/transport"
)

// tapWS records raw relay-path frames to prove the relay only ever sees
// ciphertext (plus plaintext register routing frames).
type tapWS struct {
	inner *transport.WSConn
	mu    *sync.Mutex
	tap   *[][]byte
}

func (c *tapWS) SendFrame(p []byte) error {
	c.mu.Lock()
	*c.tap = append(*c.tap, append([]byte(nil), p...))
	c.mu.Unlock()
	return c.inner.SendFrame(p)
}
func (c *tapWS) RecvFrame() ([]byte, error) { return c.inner.RecvFrame() }
func (c *tapWS) Close() error               { return c.inner.Close() }
func (c *tapWS) Kind() string                { return "tap-ws" }

func nmpRoundTrip(t *testing.T, send func([]byte) error, recv func() ([]byte, error)) {
	t.Helper()
	call := func(id, method string, params map[string]any) map[string]any {
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		if err := send(append(b, '\n')); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for {
			if time.Now().After(deadline) {
				t.Fatalf("no response for %s", method)
			}
			raw, err := recv()
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				continue
			}
			if m["id"] != id {
				continue
			}
			if m["error"] != nil {
				t.Fatalf("%s rpc error: %v", method, m["error"])
			}
			res, _ := m["result"].(map[string]any)
			return res
		}
	}
	res := call("1", "initialize", map[string]any{"protocol": api.Protocol})
	if res["protocol"] != api.Protocol {
		t.Fatalf("initialize: %+v", res)
	}
	if _, ok := call("2", "thread/list", map[string]any{})["threads"]; !ok {
		t.Fatal("thread/list missing")
	}
}

func TestNoiseOverRelayEndToEnd(t *testing.T) {
	hub := &relayHub{conns: map[string][]*transport.WSConn{}, offline: relay.NewRouter()}
	ln, err := transport.ListenWS("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		_, _ = transport.ServeWS(ln, nil, hub.serve)
	}()
	url := "ws://" + ln.Addr().String() + "/relay"

	ks, _, err := loadNoiseStatic("")
	if err != nil {
		t.Fatal(err)
	}
	gw := gateway.New(fakeNoiseCore{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var coreWSMu sync.Mutex
	var coreWS *transport.WSConn
	coreDone := make(chan error, 1)
	go func() {
		ws, err := transport.DialWS(ctx, url, nil)
		if err != nil {
			coreDone <- err
			return
		}
		coreWSMu.Lock()
		coreWS = ws
		coreWSMu.Unlock()
		defer ws.Close()
		reg, _ := json.Marshal(map[string]any{"type": "register", "core_id": "core-noise", "role": "core"})
		if err := ws.SendFrame(reg); err != nil {
			coreDone <- err
			return
		}
		coreDone <- gw.ServeNoiseConn(ctx, "relay:core-noise", ws, transport.RoleXXResponder, ks, nil)
	}()

	// UI side: register, shake, then run NMP over the encrypted bearer.
	uw, err := transport.DialWS(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer uw.Close()
	var tap [][]byte
	var mu sync.Mutex
	ui := &tapWS{inner: uw, tap: &tap, mu: &mu}
	reg, _ := json.Marshal(map[string]any{"type": "register", "core_id": "core-noise", "role": "ui"})
	if err := ui.SendFrame(reg); err != nil {
		t.Fatal(err)
	}
	ku, err := noise.GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}
	nc, err := transport.ShakeHands(ui, transport.RoleXXInitiator, ku, nil)
	if err != nil {
		t.Fatal(err)
	}
	nmpRoundTrip(t, nc.SendFrame, nc.RecvFrame)
	cancel()
	coreWSMu.Lock()
	if coreWS != nil {
		_ = coreWS.Close()
	}
	coreWSMu.Unlock()
	<-coreDone
	mu.Lock()
	defer mu.Unlock()
	if len(tap) == 0 {
		t.Fatal("no frames crossed the relay path")
	}
	for i, f := range tap {
		if bytes.Contains(f, []byte("thread/list")) || bytes.Contains(f, []byte("initialize")) || bytes.Contains(f, []byte("nekomata")) {
			t.Fatalf("plaintext leaked in relayed frame %d", i)
		}
	}
}

func TestDialChatConn(t *testing.T) {
	gw := gateway.New(fakeNoiseCore{})
	ln, err := transport.ServeTCP("127.0.0.1:0", func(fc *transport.FrameConn) {
		_ = gw.ServeConn(context.Background(), "chat-test", fc)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr := ln.Addr().String()

	// Plain bearer.
	fc, err := dialChatConn(addr, "", "")
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer fc.Close()
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "1", "method": "initialize", "params": map[string]any{}})
		if err := fc.SendFrame(append(b, '\n')); err != nil {
			t.Fatal(err)
		}
		raw, err := fc.RecvFrame()
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil || m["id"] != "1" {
			t.Fatalf("plain round trip: %q %v", raw, err)
		}
	}()

	// Unknown mode / missing peer key fail before dialing.
	if _, err := dialChatConn(addr, "bogus", ""); err == nil {
		t.Fatal("bad mode must fail")
	}
	if _, err := dialChatConn(addr, "ik", ""); err == nil {
		t.Fatal("ik without peer key must fail")
	}
}
