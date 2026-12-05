package store

import (
	"bytes"
	"crypto/rand"
	"testing"
)

func TestAtRestRoundTrip(t *testing.T) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	env, err := EncryptPayload(key, []byte("thread payload"), []byte("th-1"))
	if err != nil {
		t.Fatal(err)
	}
	pt, err := DecryptPayload(key, env, []byte("th-1"))
	if err != nil || !bytes.Equal(pt, []byte("thread payload")) {
		t.Fatalf("roundtrip: %q %v", pt, err)
	}
	if _, err := DecryptPayload(key, env, []byte("other")); err == nil {
		t.Fatal("wrong aad must fail")
	}
	bad := make([]byte, 31)
	if _, err := EncryptPayload(bad, []byte("x"), nil); err == nil {
		t.Fatal("non-32B key must fail")
	}
}
