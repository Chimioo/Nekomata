package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"nekomata/api"
	"nekomata/internal/noise"
	"nekomata/internal/relay"
	"nekomata/internal/transport"
)

// tapPipe is an in-memory bidirectional Transport that records every raw
// wire frame for plaintext-absence assertions.
type tapPipe struct {
	in, out chan []byte
	tap     *[][]byte
	mu      *sync.Mutex
	closed  chan struct{}
}

func newTapPair(tap *[][]byte, mu *sync.Mutex) (a, b *tapPipe) {
	ab := make(chan []byte, 64)
	ba := make(chan []byte, 64)
	done := make(chan struct{})
	return &tapPipe{in: ba, out: ab, tap: tap, mu: mu, closed: done},
		&tapPipe{in: ab, out: ba, tap: tap, mu: mu, closed: done}
}

func (c *tapPipe) SendFrame(p []byte) error {
	c.mu.Lock()
	*c.tap = append(*c.tap, append([]byte(nil), p...))
	c.mu.Unlock()
	select {
	case c.out <- append([]byte(nil), p...):
		return nil
	case <-c.closed:
		return context.Canceled
	}
}

func (c *tapPipe) RecvFrame() ([]byte, error) {
	select {
	case p := <-c.in:
		return p, nil
	case <-c.closed:
		return nil, context.Canceled
	}
}

func (c *tapPipe) Close() error {
	select {
	case <-c.closed:
	default:
		close(c.closed)
	}
	return nil
}

func (c *tapPipe) Kind() string { return "test-noise" }

func noiseDial(t *testing.T, p transport.Peer, role transport.NoiseRole, static *noise.Keypair, peerStatic []byte) *transport.NoiseConn {
	t.Helper()
	nc, err := transport.ShakeHands(p, role, static, peerStatic)
	if err != nil {
		t.Fatal(err)
	}
	return nc
}

func nmpCall(t *testing.T, nc *transport.NoiseConn, id, method string, params map[string]any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err := nc.SendFrame(body); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if time.Now().After(deadline) {
			t.Fatalf("no response for %s", method)
		}
		raw, err := nc.RecvFrame()
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			continue // ignore non-JSON (should not happen over Noise)
		}
		rid, _ := m["id"].(string)
		if rid != id {
			continue
		}
		if m["error"] != nil {
			t.Fatalf("%s rpc error: %v", method, m["error"])
		}
		res, _ := m["result"].(map[string]any)
		return res
	}
}

func TestNoiseServeConnRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name        string
		cRole       transport.NoiseRole
		sRole       transport.NoiseRole
		shareStatic bool
	}{
		{"xx", transport.RoleXXInitiator, transport.RoleXXResponder, false},
		{"ik", transport.RoleIKInitiator, transport.RoleIKResponder, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tap [][]byte
			var mu sync.Mutex
			a, b := newTapPair(&tap, &mu)
			ks, _ := noise.GenerateKeypair()
			kc, _ := noise.GenerateKeypair()
			var serverStatic, clientPeer []byte
			if tc.shareStatic {
				serverStatic = ks.Pub.Bytes()
				clientPeer = ks.Pub.Bytes()
			}
			_ = serverStatic
			gw := New(stubCore{})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			serveErr := make(chan error, 1)
			go func() {
				serveErr <- gw.ServeNoiseConn(ctx, "n1", b, tc.sRole, ks, nil)
			}()
			var nc *transport.NoiseConn
			nc = noiseDial(t, a, tc.cRole, kc, clientPeer)
			res := nmpCall(t, nc, "1", "initialize", map[string]any{"protocol": api.Protocol})
			if res["protocol"] != api.Protocol {
				t.Fatalf("initialize: %+v", res)
			}
			res = nmpCall(t, nc, "2", "thread/list", map[string]any{})
			if _, ok := res["threads"]; !ok {
				t.Fatalf("thread/list: %+v", res)
			}
			cancel()
			a.Close()
			b.Close()
			<-serveErr
			mu.Lock()
			defer mu.Unlock()
			if len(tap) == 0 {
				t.Fatal("no frames crossed the wire")
			}
			for i, f := range tap {
				if bytes.Contains(f, []byte("thread/list")) || bytes.Contains(f, []byte("nekomata")) {
					t.Fatalf("plaintext leaked in frame %d of %d", i, len(tap))
				}
			}
		})
	}
}

func TestNoiseServeConnMismatchFails(t *testing.T) {
	var tap [][]byte
	var mu sync.Mutex
	a, b := newTapPair(&tap, &mu)
	ks, _ := noise.GenerateKeypair()
	kc, _ := noise.GenerateKeypair()
	gw := New(stubCore{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- gw.ServeNoiseConn(ctx, "n1", b, transport.RoleIKResponder, ks, nil)
	}()
	// Client speaks XX at an IK responder: must fail, fast.
	done := make(chan error, 1)
	go func() { _, err := transport.ShakeHands(a, transport.RoleXXInitiator, kc, nil); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("pattern mismatch must fail the client handshake")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("handshake must fail, not hang")
	}
	cancel()
	a.Close()
	b.Close()
	<-serveErr
}

func TestNoiseOverRelayEndToEnd(t *testing.T) {
	r := relay.NewRouter()
	const coreID = "core-noise"
	var tap [][]byte
	var mu sync.Mutex
	// Client side of the relay path.
	uiOut := make(chan []byte, 64)
	uiIn := make(chan []byte, 64)
	done := make(chan struct{})
	var stopOnce sync.Once
	stop := func() { stopOnce.Do(func() { close(done) }) }
	defer stop()
	uiWire := &tapPipe{in: uiIn, out: uiOut, tap: &tap, mu: &mu, closed: done}
	// Courier: UI -> relay -> core, core -> UI direct (core-addressed).
	coreIn := make(chan []byte, 64)
	coreSide := &tapPipe{in: coreIn, out: make(chan []byte, 64), tap: &tap, mu: &mu, closed: done}
	go func() {
		for {
			select {
			case <-done:
				return
			case f := <-uiOut:
				_ = r.Push(coreID, f)
			}
		}
	}()
	go func() {
		tick := time.NewTicker(2 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				for _, f := range r.Pull(coreID) {
					select {
					case coreIn <- f:
					case <-done:
						return
					}
				}
			}
		}
	}()
	go func() {
		for {
			select {
			case <-done:
				return
			case f := <-coreSide.out:
				select {
				case uiIn <- f:
				case <-done:
					return
				}
			}
		}
	}()
	ks, _ := noise.GenerateKeypair()
	kc, _ := noise.GenerateKeypair()
	gw := New(stubCore{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- gw.ServeNoiseConn(ctx, "relay:"+coreID, coreSide, transport.RoleXXResponder, ks, nil)
	}()
	nc, err := transport.ShakeHands(uiWire, transport.RoleXXInitiator, kc, nil)
	if err != nil {
		t.Fatal(err)
	}
	res := nmpCall(t, nc, "1", "initialize", map[string]any{"protocol": api.Protocol})
	if res["protocol"] != api.Protocol {
		t.Fatalf("initialize over relay: %+v", res)
	}
	res = nmpCall(t, nc, "2", "thread/list", map[string]any{})
	if _, ok := res["threads"]; !ok {
		t.Fatalf("thread/list over relay: %+v", res)
	}
	cancel()
	stop()
	<-serveErr
	mu.Lock()
	defer mu.Unlock()
	if len(tap) == 0 {
		t.Fatal("no frames crossed the relay")
	}
	for i, f := range tap {
		if bytes.Contains(f, []byte("thread/list")) || bytes.Contains(f, []byte("initialize")) || bytes.Contains(f, []byte("nekomata")) {
			t.Fatalf("plaintext leaked in relayed frame %d", i)
		}
	}
}
