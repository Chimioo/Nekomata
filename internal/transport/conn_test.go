package transport

import (
	"strings"
	"testing"
	"time"
)

func TestTCPFrameRoundTrip(t *testing.T) {
	ln, err := ServeTCP("127.0.0.1:0", func(c *FrameConn) {
		defer c.Close()
		for {
			f, err := c.RecvFrame()
			if err != nil {
				return
			}
			_ = c.SendFrame(f)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, err := DialTCP(ln.Addr().String())
	if err != nil {
		if strings.Contains(err.Error(), "forbidden") || strings.Contains(err.Error(), "permission") {
			 t.Skip("sandbox blocks loopback dial")
		}
		 t.Fatal(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	msg := []byte("{\"jsonrpc\":\"2.0\",\"id\":\"1\",\"method\":\"system/info\"}")
	if err := c.SendFrame(msg); err != nil {
		t.Fatal(err)
	}
	c.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	got, err := c.RecvFrame()
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(msg) {
		t.Fatalf("echo mismatch: %s", got)
	}
}

func TestEncodeRequestLimit(t *testing.T) {
	big := strings.Repeat("A", limits.MaxFrameBytes)
	if _, err := EncodeRequest("1", "m", map[string]any{"b": big}); err == nil {
		t.Fatal("expected frame-too-large")
	}
}

func TestFaultControlNeverDropped(t *testing.T) {
	ft := NewFaultTransport(Faults{DropRate: 1.0, Seed: 7})
	_ = ft.SendFrame([]byte("{\"method\":\"item/delta\",\"seq\":1}"))
	_ = ft.SendFrame([]byte("{\"method\":\"turn/completed\"}"))
	f, err := ft.RecvFrame()
	if err != nil || !isControlFrame(f) {
		t.Fatalf("control must survive, got %s %v", f, err)
	}
	_ = ft.Close()
}
