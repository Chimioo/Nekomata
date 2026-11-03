package transport

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"unicode/utf8"

	"nekomata/api"
)

// Transport is the UI-facing frame interface (Plan 14 S3).
// Same frame, same semantics on every bearer:
// line-delimited JSON + max_frame check + UTF-8 (stdio/UDS/TCP);
// WS uses TextMessage with the same payload (WS bearer lands with net/x in M2).
type Transport interface {
	SendFrame(payload []byte) error
	RecvFrame() ([]byte, error)
	Close() error
	Kind() string
}

var limits = api.DefaultLimits()

// FrameConn is a line-delimited JSON-RPC connection over any net.Conn.
type FrameConn struct {
	conn net.Conn
	kind string
	r    *bufio.Reader
}

func NewFrameConn(c net.Conn, kind string) *FrameConn {
	return &FrameConn{conn: c, kind: kind, r: bufio.NewReaderSize(c, 64*1024)}
}

func (f *FrameConn) Kind() string { return f.kind }

func (f *FrameConn) SendFrame(payload []byte) error {
	p := payload
	if len(p) == 0 || p[len(p)-1] != 10 {
		p = append(append([]byte(nil), payload...), 10)
	}
	if len(p) > limits.MaxFrameBytes {
		return fmt.Errorf("frame too large: %d", len(p))
	}
	_, err := f.conn.Write(p)
	return err
}

func (f *FrameConn) RecvFrame() ([]byte, error) {
	line, err := f.r.ReadBytes(10)
	if err != nil {
		return nil, err
	}
	if len(line) > limits.MaxFrameBytes {
		return nil, fmt.Errorf("frame too large: %d", len(line))
	}
	if !utf8.Valid(line) {
		return nil, fmt.Errorf("frame not utf8")
	}
	return bytes.TrimSuffix(line, []byte{10}), nil
}

func (f *FrameConn) Close() error { return f.conn.Close() }

// StdioTransport wraps process stdin/stdout (child-process bearer, Plan 14 S1).
type StdioTransport struct {
	r *bufio.Reader
	w *os.File
}

func NewStdio(in io.Reader, out *os.File) *StdioTransport {
	return &StdioTransport{r: bufio.NewReaderSize(in, 64*1024), w: out}
}

func (s *StdioTransport) Kind() string { return "stdio" }

func (s *StdioTransport) SendFrame(payload []byte) error {
	p := payload
	if len(p) == 0 || p[len(p)-1] != 10 {
		p = append(append([]byte(nil), payload...), 10)
	}
	if len(p) > limits.MaxFrameBytes {
		return fmt.Errorf("frame too large: %d", len(p))
	}
	_, err := s.w.Write(p)
	return err
}

func (s *StdioTransport) RecvFrame() ([]byte, error) {
	line, err := s.r.ReadBytes(10)
	if err != nil {
		return nil, err
	}
	if len(line) > limits.MaxFrameBytes {
		return nil, fmt.Errorf("frame too large: %d", len(line))
	}
	if !utf8.Valid(line) {
		return nil, fmt.Errorf("frame not utf8")
	}
	return bytes.TrimSuffix(line, []byte{10}), nil
}

func (s *StdioTransport) Close() error { return nil }

// DialTCP opens a loopback TCP bearer (WS bearer shares this framing in M2).
func DialTCP(addr string) (*FrameConn, error) {
	c, err := net.Dial("tcp", addr)
	if err != nil {
		return nil, err
	}
	return NewFrameConn(c, "tcp"), nil
}

// ServeTCP accepts loopback connections and serves each with handler
// until EOF. It returns the listener address.
func ServeTCP(addr string, handle func(t *FrameConn)) (net.Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handle(NewFrameConn(c, "tcp"))
		}
	}()
	return ln, nil
}
