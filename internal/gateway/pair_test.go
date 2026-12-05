package gateway

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"testing"
	"time"
)

func TestPairConfirmAuth(t *testing.T) {
	pm, err := NewPairManager("core1")
	if err != nil {
		t.Fatal(err)
	}
	qr, err := pm.Mint([]string{"127.0.0.1:7788"})
	if err != nil {
		t.Fatal(err)
	}
	if qr.Code == "" || qr.NoisePub == "" {
		t.Fatal("qr incomplete")
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	dev, err := pm.Confirm(qr.Code, "ui", []byte(pub), []string{"chat"})
	if err != nil {
		t.Fatal(err)
	}
	if dev.ID != base64.RawURLEncoding.EncodeToString([]byte(pub)) {
		t.Fatal("device id must be b64(pubkey)")
	}
	// replay must fail
	if _, err := pm.Confirm(qr.Code, "ui2", []byte(pub), nil); err == nil {
		t.Fatal("replay must fail")
	}
	nonce, _, err := pm.Challenge(dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	nb, _ := base64.RawURLEncoding.DecodeString(nonce)
	sig := ed25519.Sign(priv, nb)
	scopes, err := pm.Authenticate(dev.ID, nonce, sig)
	if err != nil || len(scopes) != 1 {
		t.Fatalf("auth failed: %v", err)
	}
	// nonce single-use
	if _, err := pm.Authenticate(dev.ID, nonce, sig); err == nil {
		t.Fatal("nonce replay must fail")
	}
}

func TestPairExpiryAndRevoke(t *testing.T) {
	pm, _ := NewPairManager("core1")
	fixed := time.Now()
	pm.now = func() time.Time { return fixed }
	qr, _ := pm.Mint(nil)
	pm.now = func() time.Time { return fixed.Add(6 * time.Minute) }
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := pm.Confirm(qr.Code, "ui", []byte(pub), nil); err == nil {
		t.Fatal("expired code must fail")
	}
	// fresh code, confirm, then revoke
	pm.now = func() time.Time { return fixed }
	qr2, _ := pm.Mint(nil)
	dev, err := pm.Confirm(qr2.Code, "ui", []byte(pub), nil)
	if err != nil {
		t.Fatal(err)
	}
	pm.Revoke(dev.ID)
	if _, _, err := pm.Challenge(dev.ID); err == nil {
		t.Fatal("revoked device must fail challenge")
	}
}

func TestPairPersistHooks(t *testing.T) {
	pm, _ := NewPairManager("core1")
	var persisted []Device
	var revoked []string
	done := make(chan struct{}, 2)
	pm.OnPersistDevice = func(d Device) { persisted = append(persisted, d); done <- struct{}{} }
	pm.OnRevokeDevice = func(id string) { revoked = append(revoked, id); done <- struct{}{} }
	qr, _ := pm.Mint(nil)
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	dev, err := pm.Confirm(qr.Code, "ui", []byte(pub), []string{"chat"})
	if err != nil {
		t.Fatal(err)
	}
	if dev.Fingerprint == "" {
		t.Fatal("fingerprint must be set for out-of-band verification")
	}
	<-done
	if len(persisted) != 1 || persisted[0].ID != dev.ID {
		t.Fatalf("persist hook not fired: %+v", persisted)
	}
	pm.Revoke(dev.ID)
	<-done
	if len(revoked) != 1 || revoked[0] != dev.ID {
		t.Fatalf("revoke hook not fired: %+v", revoked)
	}
	pm2, _ := NewPairManager("core1")
	pm2.LoadPersisted(persisted)
	if _, _, err := pm2.Challenge(dev.ID); err != nil {
		t.Fatalf("rehydrated device must challenge: %v", err)
	}
}
