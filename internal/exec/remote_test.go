package exec

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"nekomata/internal/gateway"
	"nekomata/internal/noise"
	"nekomata/internal/transport"
)

// serveGateway exposes gw on loopback TCP; optNoise wraps accepted bearers
// in an XX responder session before serving NMP.
func serveGateway(t *testing.T, gw *gateway.Server, optNoise bool) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				fc := transport.NewFrameConn(c, "tcp")
				var peer transport.Peer = fc
				if optNoise {
					ks, err := noise.GenerateKeypair()
					if err != nil {
						c.Close()
						return
					}
					nc, err := transport.ShakeHands(peer, transport.RoleXXResponder, ks, nil)
					if err != nil {
						c.Close()
						return
					}
					peer = nc
				}
				_ = gw.ServeConn(ctx, "test-conn", peer)
			}(c)
		}
	}()
	return ln.Addr().String()
}

func testGW() *gateway.Server {
	gw := gateway.New(nil)
	gw.LocalRun = (&LocalExecutor{}).Run
	return gw
}

// TestRemoteRunLoopback proves Core-to-Core execution over real TCP with a
// real local executor on the far end.
func TestRemoteRunLoopback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	addr := serveGateway(t, testGW(), false)
	r, err := DialRemote(ctx, RemoteConfig{ID: "r1", Addr: addr})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer r.Close()
	if r.ID() != "r1" {
		t.Fatalf("id: %q", r.ID())
	}
	stdout, _, code, err := r.Run(ctx, "echo remote-exec-probe", "", nil, 20*time.Second)
	if err != nil || code != 0 || !strings.Contains(stdout, "remote-exec-probe") {
		t.Fatalf("run: %q code=%d err=%v", stdout, code, err)
	}
	p := r.Platform()
	if p.OS == "" || p.Arch == "" {
		t.Fatalf("platform: %+v", p)
	}
}

// TestRemoteRunNoiseXX runs the same path under an XX E2E session.
func TestRemoteRunNoiseXX(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	addr := serveGateway(t, testGW(), true)
	r, err := DialRemote(ctx, RemoteConfig{ID: "rnoise", Addr: addr, Noise: "xx"})
	if err != nil {
		t.Fatalf("dial noise: %v", err)
	}
	defer r.Close()
	stdout, _, code, err := r.Run(ctx, "echo noise-exec-probe", "", nil, 20*time.Second)
	if err != nil || code != 0 || !strings.Contains(stdout, "noise-exec-probe") {
		t.Fatalf("noise run: %q code=%d err=%v", stdout, code, err)
	}
}

// TestRemoteRunBootstrap: the M5 custody token gates the whole session.
func TestRemoteRunBootstrap(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	gw := testGW()
	gw.SetBootstrapToken("boot-e2e")
	addr := serveGateway(t, gw, false)
	if _, err := DialRemote(ctx, RemoteConfig{ID: "bad", Addr: addr}); err == nil {
		t.Fatal("dial without token must fail")
	}
	r, err := DialRemote(ctx, RemoteConfig{ID: "ok", Addr: addr, BootstrapToken: "boot-e2e"})
	if err != nil {
		t.Fatalf("dial with token: %v", err)
	}
	defer r.Close()
	if _, _, _, err := r.Run(ctx, "echo boot-probe", "", nil, 20*time.Second); err != nil {
		t.Fatalf("run with token: %v", err)
	}
}

// TestRemoteDialValidation fails closed on bad config.
func TestRemoteDialValidation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := DialRemote(ctx, RemoteConfig{Addr: "127.0.0.1:1"}); err == nil {
		t.Fatal("empty id must fail")
	}
	if _, err := DialRemote(ctx, RemoteConfig{ID: "x"}); err == nil {
		t.Fatal("empty addr must fail")
	}
	if _, err := DialRemote(ctx, RemoteConfig{ID: "x", Addr: "127.0.0.1:1", Noise: "bogus"}); err == nil {
		t.Fatal("bad noise mode must fail")
	}
	if _, err := DialRemote(ctx, RemoteConfig{ID: "x", Addr: "127.0.0.1:1", Noise: "ik"}); err == nil {
		t.Fatal("ik without peer static must fail")
	}
	// Unreachable host surfaces (fast loopback refusal).
	if _, err := DialRemote(ctx, RemoteConfig{ID: "x", Addr: "127.0.0.1:1"}); err == nil {
		t.Fatal("refused dial must fail")
	}
}
