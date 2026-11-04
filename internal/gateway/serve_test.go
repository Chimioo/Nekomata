package gateway

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"nekomata/api"
)

// testConn is an in-memory FrameConn.
type testConn struct {
	in  chan []byte
	out chan []byte
}

func newTestConn() *testConn {
	return &testConn{in: make(chan []byte, 16), out: make(chan []byte, 16)}
}

func (c *testConn) SendFrame(p []byte) error { c.out <- append([]byte(nil), p...); return nil }
func (c *testConn) RecvFrame() ([]byte, error) {
	p, ok := <-c.in
	if !ok {
		return nil, io.EOF
	}
	return p, nil
}
func (c *testConn) Close() error { return nil }
func (c *testConn) Kind() string { return "test" }

func readResponse(t *testing.T, c *testConn) map[string]any {
	t.Helper()
	select {
	case b := <-c.out:
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("bad response: %v (%s)", err, b)
		}
		return m
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for response")
		return nil
	}
}

func TestServeConnLifecycle(t *testing.T) {
	svc := stubCore{}
	gw := New(svc)
	conn := newTestConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go gw.ServeConn(ctx, "c1", conn)

	// First frame must be initialize.
	initReq := api.Request{JSONRPC: "2.0", ID: "1", Method: "initialize", Params: map[string]any{"protocol": api.Protocol}}
	b, _ := json.Marshal(initReq)
	conn.in <- b
	resp := readResponse(t, conn)
	if resp["id"] != "1" || resp["error"] != nil {
		t.Fatalf("initialize response: %+v", resp)
	}
	res := resp["result"].(map[string]any)
	if res["protocol"] != api.Protocol {
		t.Fatalf("protocol: %v", res["protocol"])
	}

	// thread/list works on the local bearer (admin default).
	b, _ = json.Marshal(api.Request{JSONRPC: "2.0", ID: "2", Method: "thread/list", Params: map[string]any{}})
	conn.in <- b
	resp = readResponse(t, conn)
	if resp["error"] != nil {
		t.Fatalf("thread/list: %+v", resp["error"])
	}

	// Unknown method -> -32601.
	b, _ = json.Marshal(api.Request{JSONRPC: "2.0", ID: "3", Method: "nope/nope", Params: map[string]any{}})
	conn.in <- b
	resp = readResponse(t, conn)
	errObj := resp["error"].(map[string]any)
	if int(errObj["code"].(float64)) != api.CodeBadMethod {
		t.Fatalf("unknown method code: %v", errObj["code"])
	}

	// initialize-gated: a fresh connection rejects non-initialize first.
	conn2 := newTestConn()
	go gw.ServeConn(ctx, "c2", conn2)
	b, _ = json.Marshal(api.Request{JSONRPC: "2.0", ID: "1", Method: "thread/list", Params: map[string]any{}})
	conn2.in <- b
	resp = readResponse(t, conn2)
	if resp["error"] == nil {
		t.Fatal("expected initialize-required error")
	}
}

func TestRemoteRequiresAuth(t *testing.T) {
	gw := NewRemote(stubCore{})
	conn := newTestConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go gw.ServeConn(ctx, "c1", conn)
	b, _ := json.Marshal(api.Request{JSONRPC: "2.0", ID: "1", Method: "initialize", Params: map[string]any{}})
	conn.in <- b
	readResponse(t, conn)
	b, _ = json.Marshal(api.Request{JSONRPC: "2.0", ID: "2", Method: "thread/list", Params: map[string]any{}})
	conn.in <- b
	resp := readResponse(t, conn)
	errObj, ok := resp["error"].(map[string]any)
	if !ok || int(errObj["code"].(float64)) != api.CodeAuth {
		t.Fatalf("expected auth error, got %+v", resp)
	}
}
