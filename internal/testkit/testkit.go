package testkit

import (
	"sync"
	"sync/atomic"
	"time"

	"nekomata/internal/domain"
)

// FakeClock is a deterministic clock.
type FakeClock struct {
	mu  sync.Mutex
	now int64
}

func NewFakeClock(startMs int64) *FakeClock { return &FakeClock{now: startMs} }
func (f *FakeClock) Now() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}
func (f *FakeClock) Advance(ms int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now += ms
}

// FakeIDGen returns deterministic IDs: test-0001, ...
type FakeIDGen struct {
	n atomic.Int64
}

func (g *FakeIDGen) NewID() domain.ID {
	v := g.n.Add(1)
	return domain.ID("01TEST" + itoa(v))
}

func itoa(v int64) string {
	s := "00000000000000000000"
	num := ""
	if v == 0 {
		num = "0"
	} else {
		var buf [20]byte
		i := len(buf)
		for v > 0 {
			i--
			buf[i] = byte('0' + v%10)
			v /= 10
		}
		num = string(buf[i:])
	}
	if len(num) >= len(s) {
		return num
	}
	return s[:len(s)-len(num)] + num
}

// Time helpers.
func FixedTime() time.Time { return time.UnixMilli(1700000000000).UTC() }

