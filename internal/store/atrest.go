package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"fmt"
)

// At-rest payload helpers (Plan 15 §37: Thread static encryption is P2 and
// optional). Opt-in envelope: nonce(12B) || ciphertext. Keys are 32B (e.g.
// from NEKOMATA_DATA_KEY or a Keystore-wrapped DEK); the store never persists
// keys. Wiring into tables is a migration-gated follow-up; these helpers land
// the primitive with test evidence so P2 can adopt it without new design.

// EncryptPayload seals plaintext with AES-256-GCM.
func EncryptPayload(key, plaintext, aad []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("atrest: key must be 32 bytes")
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(nonce)+len(plaintext)+g.Overhead())
	out = append(out, nonce...)
	out = g.Seal(out, nonce, plaintext, aad)
	return out, nil
}

// DecryptPayload opens an EncryptPayload envelope.
func DecryptPayload(key, env, aad []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("atrest: key must be 32 bytes")
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	if len(env) < g.NonceSize() {
		return nil, fmt.Errorf("atrest: envelope too short")
	}
	nonce, ct := env[:g.NonceSize()], env[g.NonceSize():]
	return g.Open(nil, nonce, ct, aad)
}
