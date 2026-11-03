// Package idgen is a stdlib-only ULID implementation (Crockford base32,
// 48-bit millis + 80-bit randomness, monotonic within the same millisecond).
// It mirrors github.com/oklog/ulid/v2 semantics for M0 offline builds.
// When network is available, domain should switch back to oklog/ulid;
// the wire format (26-char uppercase Crockford) is identical.
package idgen

import (
	"crypto/rand"
	"fmt"
	"sync"
	"time"
)

const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var (
	mu       sync.Mutex
	lastMs   int64
	lastRand [10]byte
)

type ULID [16]byte

func Now() ULID { return NewAt(time.Now().UTC()) }

func NewAt(t time.Time) ULID {
	ms := t.UnixMilli()
	var r [10]byte
	mu.Lock()
	if ms == lastMs {
		// increment 80-bit counter
		carry := true
		for i := 9; i >= 0 && carry; i-- {
			v := lastRand[i] + 1
			lastRand[i] = v
			carry = v == 0
		}
		r = lastRand
	} else {
		_, _ = rand.Read(r[:])
		lastMs = ms
		lastRand = r
	}
	mu.Unlock()
	var u ULID
	u[0] = byte(ms >> 40)
	u[1] = byte(ms >> 32)
	u[2] = byte(ms >> 24)
	u[3] = byte(ms >> 16)
	u[4] = byte(ms >> 8)
	u[5] = byte(ms)
	copy(u[6:], r[:])
	return u
}

func (u ULID) String() string {
	var out [26]byte
	// encode 48-bit time (10 chars) + 80-bit rand (16 chars), 5 bits per char
	v := uint64(u[0])<<40 | uint64(u[1])<<32 | uint64(u[2])<<24 | uint64(u[3])<<16 | uint64(u[4])<<8 | uint64(u[5])
	for i := 9; i >= 0; i-- {
		out[i] = alphabet[v&0x1F]
		v >>= 5
	}
	// randomness: 10 bytes -> 16 chars (first char only 4 bits of u[6] high? ULID spec: 2 bits unused)
	// Standard approach: treat as 130 bits total; do generic bit packing.
	var buf [16]byte
	copy(buf[6:], u[6:])
	// pack manually using big-int style shifting over 10 bytes
	carry := 0
	shift := 0
	_ = carry
	_ = shift
	// Simple: encode 80 bits as 16 groups of 5 bits from MSB
	bitpos := 0
	for i := 0; i < 16; i++ {
		val := bitsAt(u[6:], bitpos, 5)
		out[10+i] = alphabet[val]
		bitpos += 5
	}
	_ = buf
	return string(out[:])
}

func bitsAt(b []byte, off, n int) byte {
	var v int
	for i := 0; i < n; i++ {
		byteIdx := (off + i) / 8
		bitIdx := 7 - ((off + i) % 8)
		bit := (b[byteIdx] >> bitIdx) & 1
		v = (v << 1) | int(bit)
	}
	return byte(v)
}

// Parse validates a 26-char Crockford string.
func Parse(s string) (ULID, error) {
	var u ULID
	if len(s) != 26 {
		return u, fmt.Errorf("bad ulid length: %d", len(s))
	}
	rev := map[byte]byte{}
	for i := 0; i < len(alphabet); i++ {
		rev[alphabet[i]] = byte(i)
	}
	bits := make([]int, 0, 130)
	for i := 0; i < 26; i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' {
			c = c - 'a' + 'A'
		}
		v, ok := rev[c]
		if !ok {
			return u, fmt.Errorf("bad ulid char: %c", s[i])
		}
		for b := 4; b >= 0; b-- {
			bits = append(bits, int((v>>b)&1))
		}
	}
	// bits[0:2] must be zero (130 bits -> 128); we accept and drop first 2
	if len(bits) != 130 {
		return u, fmt.Errorf("bad bits")
	}
	raw := bits[2:] // 128 bits
	for i := 0; i < 16; i++ {
		var v byte
		for b := 0; b < 8; b++ {
			v = (v << 1) | byte(raw[i*8+b])
		}
		u[i] = v
	}
	return u, nil
}

func Valid(s string) bool {
	_, err := Parse(s)
	return err == nil
}

