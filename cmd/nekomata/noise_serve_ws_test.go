package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"nekomata/api"
	"nekomata/internal/gateway"
	"nekomata/internal/noise"
	"nekomata/internal/transport"
)

// noiseRoundTripWS mirrors noiseRoundTrip (TCP) over a WebSocket bearer to
// cover `serve --ws --noise xx|ik` (the WS handler must wrap with Noise just
// like the TCP path does).
func noiseRoundTripWS(t *testing.T, serverRole transport.NoiseRole, serverStatic *noise.Keypair, clientPeer []byte) {
	t.Helper()
	gw := gateway.New(fakeNoiseCore{})
	ln, err := transport.ListenWS("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	srv, err := transport.ServeWS(ln, nil, func(conn *transport.WSConn) {
		_ = gw.ServeNoiseConn(context.Background(), "n1-ws", conn, serverRole, serverStatic, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	raw, err := transport.DialWS(ctx, "ws://"+ln.Addr().String()+"/nmp", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	kc, err := noise.GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}
	var role transport.NoiseRole = transport.RoleXXInitiator
	if serverRole == transport.RoleIKResponder {
		role = transport.RoleIKInitiator
	}
	nc, err := transport.ShakeHands(raw, role, kc, clientPeer)
	if err != nil {
		t.Fatal(err)
	}
	call := func(id, method string, params map[string]any) map[string]any {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		if err := nc.SendFrame(append(b, '\n')); err != nil {
			t.Fatal(err)
		}
		rawResp, err := nc.RecvFrame()
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(rawResp, &m); err != nil {
			t.Fatalf("bad frame: %v (%q)", err, rawResp)
		}
		if m["id"] != id {
			t.Fatalf("id mismatch: %+v", m)
		}
		if m["error"] != nil {
			t.Fatalf("%s rpc error: %v", method, m["error"])
		}
		res, _ := m["result"].(map[string]any)
		return res
	}
	res := call("1", "initialize", map[string]any{"protocol": api.Protocol})
	if res["protocol"] != api.Protocol {
		t.Fatalf("initialize: %+v", res)
	}
	res = call("2", "thread/list", map[string]any{})
	if _, ok := res["threads"]; !ok {
		t.Fatalf("thread/list: %+v", res)
	}
}

func TestServeNoiseXXWS(t *testing.T) {
	ks, _, err := loadNoiseStatic("")
	if err != nil {
		t.Fatal(err)
	}
	noiseRoundTripWS(t, transport.RoleXXResponder, ks, nil)
}

func TestServeNoiseIKWS(t *testing.T) {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(200 - i)
	}
	ks, gen, err := loadNoiseStatic(writeNoiseKey(t, raw))
	if err != nil || gen {
		t.Fatal(err)
	}
	noiseRoundTripWS(t, transport.RoleIKResponder, ks, ks.Pub.Bytes())
}

func TestDialChatConnWSPlain(t *testing.T) {
	gw := gateway.New(fakeNoiseCore{})
	ln, err := transport.ListenWS("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	srv, err := transport.ServeWS(ln, nil, func(conn *transport.WSConn) {
		_ = gw.ServeConn(context.Background(), "chat-ws-plain", conn)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	fc, err := dialChatConn("ws://"+ln.Addr().String()+"/nmp", "", "")
	if err != nil {
		t.Fatal(err)
	}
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
		t.Fatalf("ws plain round trip: %q %v", raw, err)
	}
}

func TestDialChatConnWSNoiseXX(t *testing.T) {
	ks, _, err := loadNoiseStatic("")
	if err != nil {
		t.Fatal(err)
	}
	gw := gateway.New(fakeNoiseCore{})
	ln, err := transport.ListenWS("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	srv, err := transport.ServeWS(ln, nil, func(conn *transport.WSConn) {
		_ = gw.ServeNoiseConn(context.Background(), "chat-ws-noise", conn, transport.RoleXXResponder, ks, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	fc, err := dialChatConn("ws://"+ln.Addr().String()+"/nmp", "xx", "")
	if err != nil {
		t.Fatal(err)
	}
	defer fc.Close()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "1", "method": "initialize", "params": map[string]any{"protocol": api.Protocol}})
	if err := fc.SendFrame(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
	raw, err := fc.RecvFrame()
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m["id"] != "1" {
		t.Fatalf("ws noise round trip: %q %v", raw, err)
	}
	if m["error"] != nil {
		t.Fatalf("ws noise rpc error: %v", m["error"])
	}
}
