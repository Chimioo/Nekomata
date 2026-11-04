package main

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nekomata/api"
	"nekomata/internal/gateway"
	"nekomata/internal/noise"
	"nekomata/internal/transport"
)

func TestParseNoiseMode(t *testing.T) {
	if r, err := parseNoiseMode("xx"); err != nil || r != transport.RoleXXResponder {
		t.Fatalf("xx: %v %v", r, err)
	}
	if r, err := parseNoiseMode("IK"); err != nil || r != transport.RoleIKResponder {
		t.Fatalf("ik: %v %v", r, err)
	}
	for _, bad := range []string{"", "x25519", "both"} {
		if _, err := parseNoiseMode(bad); err == nil {
			t.Fatalf("must reject %q", bad)
		}
	}
}

func writeNoiseKey(t *testing.T, body []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "noise.key")
	if err := os.WriteFile(p, body, 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadNoiseStaticFormats(t *testing.T) {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i + 1)
	}
	k, gen, err := loadNoiseStatic(writeNoiseKey(t, raw))
	if err != nil || gen || len(k.Pub.Bytes()) != 32 {
		t.Fatalf("raw: %v %v", k, err)
	}
	k2, gen, err := loadNoiseStatic(writeNoiseKey(t, []byte(base64.StdEncoding.EncodeToString(raw)+"\n")))
	if err != nil || gen {
		t.Fatalf("base64: %v", err)
	}
	if !equalBytes(k.Pub.Bytes(), k2.Pub.Bytes()) {
		t.Fatal("base64 must decode to the same key")
	}
	k3, gen, err := loadNoiseStatic(writeNoiseKey(t, []byte(hex.EncodeToString(raw))))
	if err != nil || gen {
		t.Fatalf("hex: %v", err)
	}
	if !equalBytes(k.Pub.Bytes(), k3.Pub.Bytes()) {
		t.Fatal("hex must decode to the same key")
	}
	if _, _, err := loadNoiseStatic(writeNoiseKey(t, []byte("too short"))); err == nil {
		t.Fatal("short key must fail")
	}
	if _, _, err := loadNoiseStatic(writeNoiseKey(t, []byte(strings.Repeat("zz", 40)))); err == nil {
		t.Fatal("garbage must fail")
	}
	if _, _, err := loadNoiseStatic(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing file must fail")
	}
	k4, gen, err := loadNoiseStatic("")
	if err != nil || !gen || k4 == nil {
		t.Fatal("empty path must generate ephemerally")
	}
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

type fakeNoiseCore struct{}

func (fakeNoiseCore) CreateThread(projectID, title string) (api.Thread, error) {
	return api.Thread{ID: "th", ProjectID: projectID, Title: title}, nil
}
func (fakeNoiseCore) ListThreads(projectID string) ([]api.Thread, error) {
	return []api.Thread{{ID: "th", ProjectID: projectID}}, nil
}
func (fakeNoiseCore) ReadThread(threadID string, afterSeq int64, limit int) (api.Thread, []api.Item, error) {
	return api.Thread{ID: threadID}, nil, nil
}
func (fakeNoiseCore) StartTurn(threadID, text, providerID, model string) (string, error) {
	return "t1", nil
}
func (fakeNoiseCore) CreateApproval(id, threadID, tool, kind string, req map[string]any) error {
	return nil
}
func (fakeNoiseCore) CASApproval(id, fromStatus, toStatus string, resp map[string]any) (bool, error) {
	return true, nil
}

func noiseRoundTrip(t *testing.T, serverRole transport.NoiseRole, serverStatic *noise.Keypair, clientPeer []byte) {
	t.Helper()
	gw := gateway.New(fakeNoiseCore{})
	ln, err := transport.ServeTCP("127.0.0.1:0", func(fc *transport.FrameConn) {
		_ = gw.ServeNoiseConn(context.Background(), "n1", fc, serverRole, serverStatic, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	raw, err := transport.DialTCP(ln.Addr().String())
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
	_ = ctx
}

func TestServeNoiseXXTCP(t *testing.T) {
	ks, _, err := loadNoiseStatic("")
	if err != nil {
		t.Fatal(err)
	}
	noiseRoundTrip(t, transport.RoleXXResponder, ks, nil)
}

func TestServeNoiseIKTCP(t *testing.T) {
	// Stable file-backed key, as --noise-key provides it.
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(200 - i)
	}
	ks, gen, err := loadNoiseStatic(writeNoiseKey(t, raw))
	if err != nil || gen {
		t.Fatal(err)
	}
	noiseRoundTrip(t, transport.RoleIKResponder, ks, ks.Pub.Bytes())
}
