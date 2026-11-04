package noise

import (
	"bytes"
	"testing"

	"nekomata/internal/relay"
)

// TestRelaySeesOnlyCiphertext tunnels a full XX handshake plus transport
// frames through the real relay Router (Plan M6: relay forwards opaque
// frames and must never observe plaintext).
func TestRelaySeesOnlyCiphertext(t *testing.T) {
	r := relay.NewRouter()
	const coreID = "core-1"
	secret := []byte("the user secret plan")

	var relayLog [][]byte
	push := func(frame []byte) {
		relayLog = append(relayLog, append([]byte(nil), frame...))
		if err := r.Push(coreID, frame); err != nil {
			t.Fatal(err)
		}
	}
	pull := func() []byte {
		frames := r.Pull(coreID)
		if len(frames) != 1 {
			t.Fatalf("expected one frame, got %d", len(frames))
		}
		return frames[0]
	}

	ini := NewXXInitiator(mustKey(t))
	res := NewXXResponder(mustKey(t))
	m1, _ := ini.WriteMessage(nil)
	push(m1)
	if _, err := res.ReadMessage(pull()); err != nil {
		t.Fatal(err)
	}
	m2, _ := res.WriteMessage(nil)
	push(m2)
	if _, err := ini.ReadMessage(pull()); err != nil {
		t.Fatal(err)
	}
	m3, _ := ini.WriteMessage(nil)
	push(m3)
	if _, err := res.ReadMessage(pull()); err != nil {
		t.Fatal(err)
	}
	isend, _ := mustSplit(t, ini)
	_, rrecv := mustSplit(t, res)
	ct, err := isend.EncryptWithAd([]byte("nmp"), secret)
	if err != nil {
		t.Fatal(err)
	}
	push(ct)
	pt, err := rrecv.DecryptWithAd([]byte("nmp"), pull())
	if err != nil || !bytes.Equal(pt, secret) {
		t.Fatalf("e2e: %q %v", pt, err)
	}
	// The relay carried handshake + transport frames; none may contain
	// the plaintext or allow reading it back.
	for i, f := range relayLog {
		if bytes.Contains(f, secret) {
			t.Fatalf("relay observed plaintext in frame %d", i)
		}
	}
	if len(relayLog) != 4 {
		t.Fatalf("expected 3 handshake + 1 transport frames, got %d", len(relayLog))
	}
}
