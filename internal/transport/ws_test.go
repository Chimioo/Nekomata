package transport

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestWebSocketRoundTrip(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("listen unavailable:", err)
	}
	srv := &http.Server{Handler: &WSServer{Handle: func(c *WSConn) {
		for {
			p, err := c.RecvFrame()
			if err != nil {
				return
			}
			if err := c.SendFrame(append([]byte("echo:"), p...)); err != nil {
				return
			}
		}
	}}}
	go srv.Serve(ln)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := DialWS(ctx, "ws://"+ln.Addr().String()+"/nmp", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.SendFrame([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	got, err := c.RecvFrame()
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "echo:hello" {
		t.Fatalf("got %q", got)
	}
	// Large frame exercises extended length encoding.
	big := make([]byte, 70000)
	for i := range big {
		big[i] = 'x'
	}
	if err := c.SendFrame(big); err != nil {
		t.Fatal(err)
	}
	got, err = c.RecvFrame()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len("echo:")+len(big) {
		t.Fatalf("large frame length %d", len(got))
	}
}

func TestInprocPair(t *testing.T) {
	a, b := NewInprocPair()
	defer a.Close()
	defer b.Close()
	if err := a.SendFrame([]byte("x")); err != nil {
		t.Fatal(err)
	}
	got, err := b.RecvFrame()
	if err != nil || string(got) != "x" {
		t.Fatalf("got %q %v", got, err)
	}
}
