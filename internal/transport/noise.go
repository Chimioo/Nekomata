package transport

import (
	"encoding/base64"
	"fmt"

	"nekomata/internal/noise"
)

// Peer is the minimal frame bearer a handshake needs. Transport and the
// gateway's FrameConn both satisfy it structurally, so either side can dial
// without new adapter types.
type Peer interface {
	SendFrame([]byte) error
	RecvFrame() ([]byte, error)
	Close() error
	Kind() string
}

// NoiseConn tunnels NMP frames through a Noise session (M6 transport).
// It speaks the Transport interface to both sides: handshake and transport
// payloads are base64-wrapped so the ciphertext stays valid over every
// line-delimited/UTF-8 bearer (TCP/stdio/UDS/WS text) without changing
// bearer semantics. Depends only on the leaf noise package, never on
// gateway/store/agent (see ARCHITECTURE dependency rules).
type NoiseConn struct {
	peer Peer
	kind string
	send *noise.CipherState
	recv *noise.CipherState
}

// noiseAD binds ciphertexts to the NMP bearer (cross-protocol confusion).
var noiseAD = []byte("nmp/v1")

func (c *NoiseConn) Kind() string { return c.kind }

func (c *NoiseConn) Close() error { return c.peer.Close() }

// NoiseRole selects handshake pattern and side. Both ends must agree on the
// pattern (XX vs IK) or the transcript diverges and the handshake fails;
// the initiator side additionally needs the responder static for IK.
type NoiseRole int

const (
	RoleXXInitiator NoiseRole = iota
	RoleXXResponder
	RoleIKInitiator
	RoleIKResponder
)

func (r NoiseRole) initiator() bool { return r == RoleXXInitiator || r == RoleIKInitiator }
func (r NoiseRole) ik() bool         { return r == RoleIKInitiator || r == RoleIKResponder }
func (r NoiseRole) name() string {
	if r.ik() {
		return "ik"
	}
	return "xx"
}

// ShakeHands runs a full handshake over peer and returns the encrypted
// transport. IK requires the responder's raw 32-byte static on the
// initiator side (QR-preset noise_pub); XX passes nil. Mismatched
// patterns/roles fail.
func ShakeHands(peer Peer, role NoiseRole, static *noise.Keypair, peerStatic []byte) (*NoiseConn, error) {
	kind := "noise+" + role.name() + "+" + peer.Kind()
	hs, err := buildHandshake(role, static, peerStatic)
	if err != nil {
		return nil, err
	}
	myTurn := role.initiator()
	for !hs.Complete() {
		if myTurn {
			msg, err := hs.WriteMessage(nil)
			if err != nil {
				return nil, fmt.Errorf("noise handshake write: %w", err)
			}
			if err := peer.SendFrame(encodeFrame(msg)); err != nil {
				return nil, fmt.Errorf("noise handshake send: %w", err)
			}
		} else {
			raw, err := peer.RecvFrame()
			if err != nil {
				return nil, fmt.Errorf("noise handshake recv: %w", err)
			}
			msg, err := decodeFrame(raw)
			if err != nil {
				return nil, fmt.Errorf("noise handshake frame: %w", err)
			}
			if _, err := hs.ReadMessage(msg); err != nil {
				return nil, fmt.Errorf("noise handshake read: %w", err)
			}
		}
		myTurn = !myTurn
	}
	send, recv, err := hs.Split()
	if err != nil {
		return nil, err
	}
	return &NoiseConn{peer: peer, kind: kind, send: send, recv: recv}, nil
}

func buildHandshake(role NoiseRole, static *noise.Keypair, peerStatic []byte) (*noise.HandshakeState, error) {
	if static == nil {
		return nil, fmt.Errorf("noise: local static key required")
	}
	switch role {
	case RoleIKInitiator:
		if len(peerStatic) == 0 {
			return nil, fmt.Errorf("noise: IK initiator needs the responder static")
		}
		rs, err := noise.PublicKey(peerStatic)
		if err != nil {
			return nil, fmt.Errorf("noise: bad responder static: %w", err)
		}
		return noise.NewIKInitiator(static, rs), nil
	case RoleIKResponder:
		return noise.NewIKResponder(static), nil
	case RoleXXInitiator:
		return noise.NewXXInitiator(static), nil
	case RoleXXResponder:
		return noise.NewXXResponder(static), nil
	default:
		return nil, fmt.Errorf("noise: unknown role %d", int(role))
	}
}

func encodeFrame(raw []byte) []byte {
	out := make([]byte, base64.StdEncoding.EncodedLen(len(raw)))
	base64.StdEncoding.Encode(out, raw)
	return out
}

func decodeFrame(frame []byte) ([]byte, error) {
	out := make([]byte, base64.StdEncoding.DecodedLen(len(frame)))
	n, err := base64.StdEncoding.Decode(out, frame)
	if err != nil {
		return nil, fmt.Errorf("noise: bad frame encoding: %w", err)
	}
	return out[:n], nil
}

// SendFrame encrypts one NMP frame; oversize ciphertext is rejected like the
// line bearers reject oversize plaintext.
func (c *NoiseConn) SendFrame(payload []byte) error {
	ct, err := c.send.EncryptWithAd(noiseAD, payload)
	if err != nil {
		return fmt.Errorf("noise encrypt: %w", err)
	}
	enc := encodeFrame(ct)
	if len(enc)+1 > limits.MaxFrameBytes {
		return fmt.Errorf("frame too large: %d", len(enc))
	}
	return c.peer.SendFrame(enc)
}

// RecvFrame decrypts one NMP frame; tampered frames fail authentication and
// surface as errors, never as plaintext.
func (c *NoiseConn) RecvFrame() ([]byte, error) {
	raw, err := c.peer.RecvFrame()
	if err != nil {
		return nil, err
	}
	ct, err := decodeFrame(raw)
	if err != nil {
		return nil, err
	}
	pt, err := c.recv.DecryptWithAd(noiseAD, ct)
	if err != nil {
		return nil, fmt.Errorf("noise decrypt: %w", err)
	}
	return pt, nil
}
