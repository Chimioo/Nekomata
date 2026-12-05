package gateway

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Device is one registered endpoint (Plan 14 S2, 01 S3.2).
type Device struct {
	ID          string   `json:"id"` // device_id = base64url(ed25519 pubkey)
	Name        string   `json:"name"`
	PubKey      []byte   `json:"-"`
	Fingerprint string   `json:"fingerprint"` // hex(sha256(pubkey)), shown for out-of-band verification
	Scopes      []string `json:"scopes"`
	CreatedAt   int64    `json:"created_at"`
	LastSeen    int64    `json:"last_seen"`
	Revoked     bool     `json:"revoked"`
}

// PairCode is a single-use 5-minute pairing secret (QR payload carrier).
type PairCode struct {
	Code      string // base64url(32B)
	NoisePub  string // base64url(X25519 pub) for inner Noise IK (M6 uses it)
	ExpiresAt int64
	Used      bool
}

// QRInfo is the QR payload (Plan 14 S2).
type QRInfo struct {
	CoreID    string   `json:"core_id"`
	NoisePub  string   `json:"noise_pub"`
	Addrs     []string `json:"addrs"`
	Code      string   `json:"code"`
	ExpiresAt int64    `json:"expires_at"`
}

// PairManager owns codes, nonces and the device registry.
type PairManager struct {
	mu        sync.Mutex
	coreID    string
	edPriv    ed25519.PrivateKey
	noisePriv *ecdh.PrivateKey
	codes     map[string]*PairCode
	nonces    map[string]int64 // nonce b64 -> expiry
	devices   map[string]*Device
	now       func() time.Time
	// Persistence hooks keep the gateway dependency-clean (Plan 00 S2: no
	// internal/store import). Serve wires them to the sqlite/memory store;
	// memory-only operation remains valid when nil.
	OnPersistDevice func(d Device)
	OnRevokeDevice  func(id string)
}

func NewPairManager(coreID string) (*PairManager, error) {
	_, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	xk, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &PairManager{
		coreID: coreID, edPriv: edPriv, noisePriv: xk,
		codes: map[string]*PairCode{}, nonces: map[string]int64{},
		devices: map[string]*Device{}, now: time.Now,
	}, nil
}

// Mint creates a single-use code + QR payload (5min TTL).
func (p *PairManager) Mint(addrs []string) (QRInfo, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return QRInfo{}, err
	}
	code := base64.RawURLEncoding.EncodeToString(raw[:])
	npub := base64.RawURLEncoding.EncodeToString(p.noisePriv.PublicKey().Bytes())
	exp := p.now().Add(5 * time.Minute)
	p.mu.Lock()
	p.codes[code] = &PairCode{Code: code, NoisePub: npub, ExpiresAt: exp.UnixMilli()}
	p.mu.Unlock()
	return QRInfo{CoreID: p.coreID, NoisePub: npub, Addrs: addrs, Code: code, ExpiresAt: exp.UnixMilli()}, nil
}

// Confirm redeems a code (single-use, expiry + replay rejected, audited by caller).
func (p *PairManager) Confirm(code, name string, pubkey []byte, scopes []string) (*Device, error) {
	p.mu.Lock()
	c, ok := p.codes[code]
	if !ok || c.Used || p.now().UnixMilli() > c.ExpiresAt {
		p.mu.Unlock()
		return nil, fmt.Errorf("bad or expired pair code")
	}
	if len(pubkey) != ed25519.PublicKeySize {
		p.mu.Unlock()
		return nil, fmt.Errorf("bad pubkey length")
	}
	c.Used = true
	id := base64.RawURLEncoding.EncodeToString(pubkey)
	fp := sha256.Sum256(pubkey)
	d := &Device{ID: id, Name: name, PubKey: append([]byte(nil), pubkey...),
		Fingerprint: strings.ToLower(hex.EncodeToString(fp[:])),
		Scopes:      scopes,
		CreatedAt:   p.now().UnixMilli(), LastSeen: p.now().UnixMilli()}
	p.devices[id] = d
	snap := *d
	persist := p.OnPersistDevice
	p.mu.Unlock()
	if persist != nil {
		// Best-effort mirror for restart recovery; memory CAS stays
		// authoritative so pairing never blocks on store IO.
		go persist(snap)
	}
	return d, nil
}

// Challenge issues a single-use 5min nonce for authenticate{device_id,nonce,signature}.
func (p *PairManager) Challenge(deviceID string) (nonce string, serverTime int64, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	d, ok := p.devices[deviceID]
	if !ok || d.Revoked {
		return "", 0, fmt.Errorf("unknown device")
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", 0, err
	}
	nonce = base64.RawURLEncoding.EncodeToString(raw[:])
	p.nonces[nonce] = p.now().Add(5 * time.Minute).UnixMilli()
	return nonce, p.now().UnixMilli(), nil
}

// Authenticate verifies ed25519(nonce) and refreshes last_seen.
func (p *PairManager) Authenticate(deviceID, nonce string, sig []byte) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	d, ok := p.devices[deviceID]
	if !ok || d.Revoked {
		return nil, fmt.Errorf("unknown device")
	}
	exp, ok := p.nonces[nonce]
	if !ok || p.now().UnixMilli() > exp {
		return nil, fmt.Errorf("bad nonce")
	}
	delete(p.nonces, nonce)
	nb, err := base64.RawURLEncoding.DecodeString(nonce)
	if err != nil {
		return nil, fmt.Errorf("bad nonce encoding")
	}
	if !ed25519.Verify(ed25519.PublicKey(d.PubKey), nb, sig) {
		return nil, fmt.Errorf("bad signature")
	}
	d.LastSeen = p.now().UnixMilli()
	return d.Scopes, nil
}

// Revoke immediately disconnects + blacklists (Plan 14 S2).
func (p *PairManager) Revoke(deviceID string) {
	p.mu.Lock()
	if d, ok := p.devices[deviceID]; ok {
		d.Revoked = true
	}
	hook := p.OnRevokeDevice
	p.mu.Unlock()
	if hook != nil {
		go hook(deviceID)
	}
}

// LoadPersisted rehydrates the in-memory registry from the store mirror
// (restart recovery; store stays the durable mirror, memory stays the race
// authority for the current boot).
func (p *PairManager) LoadPersisted(devs []Device) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, d := range devs {
		cp := d
		p.devices[cp.ID] = &cp
	}
}

// QRJSON renders the payload for display.
func QRJSON(q QRInfo) string {
	b, _ := json.Marshal(q)
	return string(b)
}
