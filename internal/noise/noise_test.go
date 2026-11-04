package noise

import (
	"bytes"
	"testing"
)

func mustKey(t *testing.T) *Keypair {
	t.Helper()
	k, err := GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func mustSplit(t *testing.T, h *HandshakeState) (send, recv *CipherState) {
	t.Helper()
	s, r, err := h.Split()
	if err != nil {
		t.Fatal(err)
	}
	return s, r
}

// driveXX runs a full XX handshake over in-memory pipes.
func driveXX(t *testing.T, ini, res *HandshakeState) {
	t.Helper()
	m1, err := ini.WriteMessage(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := res.ReadMessage(m1); err != nil {
		t.Fatal(err)
	}
	m2, err := res.WriteMessage(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ini.ReadMessage(m2); err != nil {
		t.Fatal(err)
	}
	m3, err := ini.WriteMessage(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := res.ReadMessage(m3); err != nil {
		t.Fatal(err)
	}
	if !ini.Complete() || !res.Complete() {
		t.Fatal("handshake must complete")
	}
}

func TestXXRoundTrip(t *testing.T) {
	ini, res := NewXXInitiator(mustKey(t)), NewXXResponder(mustKey(t))
	driveXX(t, ini, res)
	isend, irecv := mustSplit(t, ini)
	rsend, rrecv := mustSplit(t, res)
	ct, err := isend.EncryptWithAd(nil, []byte("hello core"))
	if err != nil {
		t.Fatal(err)
	}
	pt, err := rrecv.DecryptWithAd(nil, ct)
	if err != nil || string(pt) != "hello core" {
		t.Fatalf("forward: %q %v", pt, err)
	}
	ct2, err := rsend.EncryptWithAd(nil, []byte("hello ui"))
	if err != nil {
		t.Fatal(err)
	}
	pt2, err := irecv.DecryptWithAd(nil, ct2)
	if err != nil || string(pt2) != "hello ui" {
		t.Fatalf("reverse: %q %v", pt2, err)
	}
}

func TestXXFreshness(t *testing.T) {
	a, b := mustKey(t), mustKey(t)
	// Same statics, fresh ephemerals => distinct session keys, verified by
	// distinct first ciphertexts under identical plaintext/ad.
	ini1, res1 := NewXXInitiator(a), NewXXResponder(b)
	driveXX(t, ini1, res1)
	s1, _ := mustSplit(t, ini1)
	c1, _ := s1.EncryptWithAd(nil, bytes.Repeat([]byte{1}, 32))
	ini2, res2 := NewXXInitiator(a), NewXXResponder(b)
	driveXX(t, ini2, res2)
	s2, _ := mustSplit(t, ini2)
	c2, _ := s2.EncryptWithAd(nil, bytes.Repeat([]byte{1}, 32))
	if bytes.Equal(c1, c2) {
		t.Fatal("fresh ephemerals must yield distinct session keys")
	}
}

func TestXXTranscriptTamperFails(t *testing.T) {
	// Tampering message 1's e is undetectable at read time (no key mixed
	// yet — correct Noise behavior), but it must break the handshake at
	// the first authenticated step.
	ini, res := NewXXInitiator(mustKey(t)), NewXXResponder(mustKey(t))
	m1, _ := ini.WriteMessage(nil)
	m1[10] ^= 0xff
	if _, err := res.ReadMessage(m1); err != nil {
		t.Fatalf("message 1 has no auth yet: %v", err)
	}
	m2, err := res.WriteMessage(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ini.ReadMessage(m2); err == nil {
		t.Fatal("diverged ee must fail at message 2")
	}

	// Tampering an authenticated message fails immediately.
	ini2, res2 := NewXXInitiator(mustKey(t)), NewXXResponder(mustKey(t))
	a1, _ := ini2.WriteMessage(nil)
	if _, err := res2.ReadMessage(a1); err != nil {
		t.Fatal(err)
	}
	a2, _ := res2.WriteMessage(nil)
	a2[len(a2)-1] ^= 0xff
	if _, err := ini2.ReadMessage(a2); err == nil {
		t.Fatal("tampered message 2 must fail")
	}

	ini3, res3 := NewXXInitiator(mustKey(t)), NewXXResponder(mustKey(t))
	b1, _ := ini3.WriteMessage(nil)
	_, _ = res3.ReadMessage(b1)
	b2, _ := res3.WriteMessage(nil)
	_, _ = ini3.ReadMessage(b2)
	b3, _ := ini3.WriteMessage(nil)
	b3[len(b3)-1] ^= 0x01
	if _, err := res3.ReadMessage(b3); err == nil {
		t.Fatal("tampered message 3 must fail")
	}
}

func TestXXCiphertextTamperFails(t *testing.T) {
	ini, res := NewXXInitiator(mustKey(t)), NewXXResponder(mustKey(t))
	driveXX(t, ini, res)
	isend, _ := mustSplit(t, ini)
	_, rrecv := mustSplit(t, res)
	ct, _ := isend.EncryptWithAd([]byte("ad"), []byte("secret"))
	ct[len(ct)-1] ^= 0x01
	if _, err := rrecv.DecryptWithAd([]byte("ad"), ct); err == nil {
		t.Fatal("tampered ciphertext must fail")
	}
	bad, _ := isend.EncryptWithAd([]byte("wrong-ad"), []byte("x"))
	if _, err := rrecv.DecryptWithAd([]byte("ad"), bad); err == nil {
		t.Fatal("wrong ad must fail")
	}
}

func TestIKRoundTrip(t *testing.T) {
	sInit, sResp := mustKey(t), mustKey(t)
	ini := NewIKInitiator(sInit, sResp.Pub)
	res := NewIKResponder(sResp)
	m1, err := ini.WriteMessage(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := res.ReadMessage(m1); err != nil {
		t.Fatal(err)
	}
	m2, err := res.WriteMessage(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ini.ReadMessage(m2); err != nil {
		t.Fatal(err)
	}
	if !ini.Complete() || !res.Complete() {
		t.Fatal("IK must complete")
	}
	isend, _ := mustSplit(t, ini)
	_, rrecv := mustSplit(t, res)
	ct, _ := isend.EncryptWithAd(nil, []byte("ik ok"))
	pt, err := rrecv.DecryptWithAd(nil, ct)
	if err != nil || string(pt) != "ik ok" {
		t.Fatalf("IK round trip: %q %v", pt, err)
	}
}

func TestIKWrongResponderKeyFails(t *testing.T) {
	sInit := mustKey(t)
	other := mustKey(t)
	ini := NewIKInitiator(sInit, other.Pub) // wrong pre-shared static
	res := NewIKResponder(mustKey(t))
	m1, err := ini.WriteMessage(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := res.ReadMessage(m1); err == nil {
		t.Fatal("wrong rs must fail authentication")
	}
}

func TestMalformedHandshakeNoPanic(t *testing.T) {
	// Under 32 bytes the e token cannot parse; longer inputs are accepted
	// as e + (transcript-bound) payload — authentication happens at the
	// first MixKey step, so acceptance here is correct Noise behavior.
	tooShort := [][]byte{nil, {}, {0x01}, bytes.Repeat([]byte{7}, 31)}
	for _, s := range tooShort {
		res := NewXXResponder(mustKey(t))
		if _, err := res.ReadMessage(s); err == nil {
			t.Fatalf("short %d bytes must error", len(s))
		}
		if res.Complete() {
			t.Fatal("malformed input must not complete")
		}
	}
	long := append(bytes.Repeat([]byte{8}, 200), bytes.Repeat([]byte{9}, 70000)...)
	res := NewXXResponder(mustKey(t))
	if _, err := res.ReadMessage(long); err == nil {
		t.Fatal("oversize handshake message must be rejected")
	}
	for _, s := range [][]byte{bytes.Repeat([]byte{8}, 200)} {
		ini := NewXXInitiator(mustKey(t))
		if _, err := ini.ReadMessage(s); err == nil {
			t.Fatal("wrong-turn read must error")
		}
	}
}

func TestNonceExhaustionGuard(t *testing.T) {
	c := &CipherState{}
	c.initializeKey([32]byte{1, 2, 3})
	c.n = maxNonce - 1
	if _, err := c.EncryptWithAd(nil, []byte("last")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.EncryptWithAd(nil, []byte("over")); err != ErrNonceExhausted {
		t.Fatalf("must refuse past 2^64-1: %v", err)
	}
}

// FuzzHandshake feeds arbitrary bytes as the responder's first message:
// malformed input must error, never panic, never complete.
func FuzzHandshake(f *testing.F) {
	seeds := [][]byte{nil, {}, {0x01}, bytes.Repeat([]byte{7}, 31), bytes.Repeat([]byte{8}, 200)}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		k, err := GenerateKeypair()
		if err != nil {
			t.Skip("no entropy")
		}
		res := NewXXResponder(k)
		_, err = res.ReadMessage(raw)
		if len(raw) < dhLen {
			if err == nil {
				t.Fatalf("short %d bytes must error", len(raw))
			}
			return
		}
		if len(raw) > maxHandshakeMessage && err == nil {
			t.Fatal("oversize handshake must be rejected")
		}
		// Longer inputs are e + transcript-bound payload: acceptance is
		// correct, completion from one message is not.
		if res.Complete() {
			t.Fatal("single message must not complete XX")
		}
	})
}
