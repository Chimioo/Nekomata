package transport

import (
	"bytes"
	"crypto/ecdh"
	"fmt"
	"sync"
	"testing"
	"time"

	"nekomata/internal/noise"
	"nekomata/internal/relay"
)

// pipeConn is a bidirectional in-memory Transport for handshake tests.
type pipeConn struct {
	in     chan []byte
	out    chan []byte
	closed chan struct{}
}

func newPipePair() (a, b *pipeConn) {
	ab := make(chan []byte, 64)
	ba := make(chan []byte, 64)
	done := make(chan struct{})
	return &pipeConn{in: ba, out: ab, closed: done},
		&pipeConn{in: ab, out: ba, closed: done}
}

func (c *pipeConn) SendFrame(p []byte) error {
	select {
	case c.out <- append([]byte(nil), p...):
		return nil
	case <-c.closed:
		return fmt.Errorf("pipe closed")
	}
}
func (c *pipeConn) RecvFrame() ([]byte, error) {
	select {
	case p := <-c.in:
		return p, nil
	case <-c.closed:
		return nil, fmt.Errorf("pipe closed")
	case <-time.After(5 * time.Second):
		return nil, fmt.Errorf("pipe timeout")
	}
}
func (c *pipeConn) Close() error { select { case <-c.closed: default: close(c.closed) }; return nil }
func (c *pipeConn) Kind() string { return "pipe" }

func shake(t *testing.T, a, b Transport, ra, rb NoiseRole, aStatic, bStatic *noise.Keypair, aPeer *ecdh.PublicKey) (*NoiseConn, *NoiseConn) {
	t.Helper()
	var ca, cb *NoiseConn
	var ea, eb error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); ca, ea = ShakeHands(a, ra, aStatic, aPeer) }()
	go func() { defer wg.Done(); cb, eb = ShakeHands(b, rb, bStatic, nil) }()
	wg.Wait()
	if ea != nil || eb != nil {
		t.Fatalf("handshake: %v %v", ea, eb)
	}
	return ca, cb
}

func TestNoiseXXRoundTrip(t *testing.T) {
	a, b := newPipePair()
	defer a.Close()
	ka, _ := noise.GenerateKeypair()
	kb, _ := noise.GenerateKeypair()
	ca, cb := shake(t, a, b, RoleXXInitiator, RoleXXResponder, ka, kb, nil)
	if ca.Kind() != "noise+xx+pipe" || cb.Kind() != "noise+xx+pipe" {
		t.Fatalf("kinds: %s %s", ca.Kind(), cb.Kind())
	}
	if err := ca.SendFrame([]byte(`{"method":"system/ping"}`)); err != nil {
		t.Fatal(err)
	}
	got, err := cb.RecvFrame()
	if err != nil || string(got) != `{"method":"system/ping"}` {
		t.Fatalf("forward: %q %v", got, err)
	}
	if err := cb.SendFrame([]byte(`{"result":"pong"}`)); err != nil {
		t.Fatal(err)
	}
	got, err = ca.RecvFrame()
	if err != nil || string(got) != `{"result":"pong"}` {
		t.Fatalf("backward: %q %v", got, err)
	}
}

func TestNoiseIKRoundTrip(t *testing.T) {
	a, b := newPipePair()
	defer a.Close()
	ka, _ := noise.GenerateKeypair()
	kb, _ := noise.GenerateKeypair()
	// QR-style: initiator pre-shares the responder static.
	ca, cb := shake(t, a, b, RoleIKInitiator, RoleIKResponder, ka, kb, kb.Pub)
	if ca.Kind() != "noise+ik+pipe" || cb.Kind() != "noise+ik+pipe" {
		t.Fatalf("kinds: %s %s", ca.Kind(), cb.Kind())
	}
	if err := ca.SendFrame([]byte("hello-ik")); err != nil {
		t.Fatal(err)
	}
	got, err := cb.RecvFrame()
	if err != nil || string(got) != "hello-ik" {
		t.Fatalf("ik: %q %v", got, err)
	}
}

func TestNoiseIKWrongPeerFails(t *testing.T) {
	a, b := newPipePair()
	defer a.Close()
	ka, _ := noise.GenerateKeypair()
	kb, _ := noise.GenerateKeypair()
	wrong, _ := noise.GenerateKeypair()
	done := make(chan error, 2)
	go func() { _, err := ShakeHands(a, RoleIKInitiator, ka, wrong.Pub); done <- err }()
	go func() { _, err := ShakeHands(b, RoleIKResponder, kb, nil); done <- err }()
	// The initiator must fail (transcript binds the pre-shared static);
	// drain the responder so no goroutine leaks.
	err1 := <-done
	a.Close()
	err2 := <-done
	if err1 == nil && err2 == nil {
		t.Fatal("wrong pre-shared static must fail the handshake")
	}
}

func TestNoiseTamperedFrameFails(t *testing.T) {
	ab := make(chan []byte, 64)
	ba := make(chan []byte, 64)
	done := make(chan struct{})
	mkPipe := func(in, out chan []byte) *pipeConn { return &pipeConn{in: in, out: out, closed: done} }
	defer close(done)
	ka, _ := noise.GenerateKeypair()
	kb, _ := noise.GenerateKeypair()
	var ca, cb *NoiseConn
	var ea, eb error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); ca, ea = ShakeHands(mkPipe(ba, ab), RoleXXInitiator, ka, nil) }()
	go func() { defer wg.Done(); cb, eb = ShakeHands(mkPipe(ab, ba), RoleXXResponder, kb, nil) }()
	wg.Wait()
	if ea != nil || eb != nil {
		t.Fatalf("handshake: %v %v", ea, eb)
	}
	// Steal one wire frame, flip a byte, requeue it.
	if err := ca.SendFrame([]byte("secret")); err != nil {
		t.Fatal(err)
	}
	raw := <-ab
	raw[len(raw)/2] ^= 0x01
	ab <- raw
	if _, err := cb.RecvFrame(); err == nil {
		t.Fatal("tampered transport frame must fail authentication")
	}
	_ = ca
}

func TestNoisePatternMismatchFails(t *testing.T) {
	// XX initiator vs IK responder: transcript shapes diverge, so the
	// handshake must fail fast and deterministically (no hang).
	a, b := newPipePair()
	defer a.Close()
	ka, _ := noise.GenerateKeypair()
	kb, _ := noise.GenerateKeypair()
	done := make(chan error, 2)
	go func() { _, err := ShakeHands(a, RoleXXInitiator, ka, nil); done <- err }()
	go func() { _, err := ShakeHands(b, RoleIKResponder, kb, nil); done <- err }()
	err1 := <-done
	a.Close()
	err2 := <-done
	if err1 == nil && err2 == nil {
		t.Fatal("pattern mismatch must fail the handshake")
	}
}

func TestNoiseOversizeRejected(t *testing.T) {
	a, b := newPipePair()
	defer a.Close()
	ka, _ := noise.GenerateKeypair()
	kb, _ := noise.GenerateKeypair()
	ca, _ := shake(t, a, b, RoleXXInitiator, RoleXXResponder, ka, kb, nil)
	huge := bytes.Repeat([]byte("z"), limits.MaxFrameBytes)
	if err := ca.SendFrame(huge); err == nil {
		t.Fatal("oversize ciphertext must be rejected")
	}
}

// TestNoiseOverRelay routes an encrypted session through the real relay
// Router keyed by core_id: the relay only ever sees opaque frames, and the
// endpoints recover the plaintext (M6 E2E transport proof).
func TestNoiseOverRelay(t *testing.T) {
	const coreID = "core-9"
	secret := []byte("relay e2e secret payload")
	r := relay.NewRouter()

	// UI side and core side pipes; couriers shuttle pipe output through relay.
	uiOut := make(chan []byte, 64)
	uiIn := make(chan []byte, 64)
	coreOut := make(chan []byte, 64)
	coreIn := make(chan []byte, 64)
	done := make(chan struct{})
	defer close(done)
	uiPipe := &pipeConn{in: uiIn, out: uiOut, closed: done}
	corePipe := &pipeConn{in: coreIn, out: coreOut, closed: done}
	var seen [][]byte
	var mu sync.Mutex
	// ui -> relay
	go func() {
		for {
			select {
			case <-done:
				return
			case f := <-uiOut:
				mu.Lock()
				seen = append(seen, append([]byte(nil), f...))
				mu.Unlock()
				_ = r.Push(coreID, f)
			}
		}
	}()
	// relay -> core, core -> ui direct (relay is core-addressed).
	go func() {
		for {
			select {
			case <-done:
				return
			case f := <-coreOut:
				select {
				case uiIn <- f:
				case <-done:
					return
				}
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

	ka, _ := noise.GenerateKeypair()
	kb, _ := noise.GenerateKeypair()
	var ui, core *NoiseConn
	var eu, ec error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); ui, eu = ShakeHands(uiPipe, RoleXXInitiator, ka, nil) }()
	go func() { defer wg.Done(); core, ec = ShakeHands(corePipe, RoleXXResponder, kb, nil) }()
	wg.Wait()
	if eu != nil || ec != nil {
		t.Fatalf("relay handshake: %v %v", eu, ec)
	}
	if err := ui.SendFrame(secret); err != nil {
		t.Fatal(err)
	}
	// The courier pumps relay -> coreIn; read with a timeout guard.
	type res struct {
		pt  []byte
		err error
	}
	ch := make(chan res, 1)
	go func() {
		pt, err := core.RecvFrame()
		ch <- res{pt, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil || !bytes.Equal(r.pt, secret) {
			t.Fatalf("e2e: %q %v", r.pt, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no transport frame arrived")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) == 0 {
		t.Fatal("relay carried no frames")
	}
	for i, f := range seen {
		if bytes.Contains(f, secret) {
			t.Fatalf("relay observed plaintext in frame %d", i)
		}
	}
}
