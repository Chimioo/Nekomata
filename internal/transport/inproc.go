package transport

import (
	"errors"
	"sync"
)

// InprocTransport is an in-memory frame pair (Embedded / tests, Plan 14 §3).
type InprocTransport struct {
	in     chan []byte
	out    chan []byte
	mu     sync.Mutex
	closed bool
}

func NewInprocPair() (*InprocTransport, *InprocTransport) {
	a2b := make(chan []byte, 1024)
	b2a := make(chan []byte, 1024)
	a := &InprocTransport{in: b2a, out: a2b}
	b := &InprocTransport{in: a2b, out: b2a}
	return a, b
}

func (t *InprocTransport) Kind() string { return "inproc" }

func (t *InprocTransport) SendFrame(p []byte) error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return errors.New("inproc closed")
	}
	t.mu.Unlock()
	cp := append([]byte(nil), p...)
	t.out <- cp
	return nil
}

func (t *InprocTransport) RecvFrame() ([]byte, error) {
	p, ok := <-t.in
	if !ok {
		return nil, errors.New("inproc closed")
	}
	return p, nil
}

func (t *InprocTransport) Close() error {
	t.mu.Lock()
	if !t.closed {
		t.closed = true
		close(t.out)
	}
	t.mu.Unlock()
	return nil
}
