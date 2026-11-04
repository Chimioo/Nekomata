package transport

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Minimal RFC6455 WebSocket transport (text messages only), stdlib-only.
// Same NMP semantics as every other bearer (Plan 01 §10: canonical JSON, not
// wire bytes). Handles fragmentation, ping/pong and close.

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

const (
	opCont  = 0x0
	opText  = 0x1
	opBin   = 0x2
	opClose = 0x8
	opPing  = 0x9
	opPong  = 0xA
)

// WSConn implements Transport over a websocket connection.
type WSConn struct {
	conn   net.Conn
	r      *bufio.Reader
	w      *bufio.Writer
	client bool
	mu     sync.Mutex
	closed bool
}

func (c *WSConn) Kind() string { return "ws" }

func (c *WSConn) SendFrame(payload []byte) error {
	if len(payload) > limits.MaxFrameBytes {
		return fmt.Errorf("frame too large: %d", len(payload))
	}
	return c.writeMessage(opText, payload)
}

func (c *WSConn) writeMessage(op byte, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("websocket closed")
	}
	hdr := make([]byte, 0, 14)
	hdr = append(hdr, 0x80|op)
	mask := c.client
	n := len(payload)
	switch {
	case n < 126:
		b := byte(n)
		if mask {
			b |= 0x80
		}
		hdr = append(hdr, b)
	case n <= 65535:
		b := byte(126)
		if mask {
			b |= 0x80
		}
		hdr = append(hdr, b, byte(n>>8), byte(n))
	default:
		b := byte(127)
		if mask {
			b |= 0x80
		}
		hdr = append(hdr, b)
		var l [8]byte
		binary.BigEndian.PutUint64(l[:], uint64(n))
		hdr = append(hdr, l[:]...)
	}
	body := payload
	if mask {
		var key [4]byte
		if _, err := rand.Read(key[:]); err != nil {
			return err
		}
		hdr = append(hdr, key[:]...)
		body = make([]byte, len(payload))
		for i := range payload {
			body[i] = payload[i] ^ key[i%4]
		}
	}
	if _, err := c.w.Write(hdr); err != nil {
		return err
	}
	if _, err := c.w.Write(body); err != nil {
		return err
	}
	return c.w.Flush()
}

func (c *WSConn) RecvFrame() ([]byte, error) {
	var msg []byte
	for {
		fin, op, payload, err := c.readFrame()
		if err != nil {
			return nil, err
		}
		switch op {
		case opPing:
			_ = c.writeMessage(opPong, payload)
			continue
		case opPong:
			continue
		case opClose:
			_ = c.writeMessage(opClose, nil)
			c.mu.Lock()
			c.closed = true
			c.mu.Unlock()
			return nil, io.EOF
		case opText, opBin:
			msg = append(msg, payload...)
		case opCont:
			msg = append(msg, payload...)
		default:
			return nil, fmt.Errorf("websocket: unknown opcode %d", op)
		}
		if fin {
			return msg, nil
		}
	}
}

func (c *WSConn) readFrame() (bool, byte, []byte, error) {
	var h [2]byte
	if _, err := io.ReadFull(c.r, h[:]); err != nil {
		return false, 0, nil, err
	}
	fin := h[0]&0x80 != 0
	op := h[0] & 0x0F
	masked := h[1]&0x80 != 0
	n := int64(h[1] & 0x7F)
	switch n {
	case 126:
		var b [2]byte
		if _, err := io.ReadFull(c.r, b[:]); err != nil {
			return false, 0, nil, err
		}
		n = int64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err := io.ReadFull(c.r, b[:]); err != nil {
			return false, 0, nil, err
		}
		n = int64(binary.BigEndian.Uint64(b[:]))
	}
	if n < 0 || n > int64(limits.MaxFrameBytes) {
		return false, 0, nil, fmt.Errorf("websocket frame too large: %d", n)
	}
	var key [4]byte
	if masked {
		if _, err := io.ReadFull(c.r, key[:]); err != nil {
			return false, 0, nil, err
		}
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(c.r, payload); err != nil {
		return false, 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= key[i%4]
		}
	}
	return fin, op, payload, nil
}

func (c *WSConn) Close() error {
	_ = c.writeMessage(opClose, []byte{0x03, 0xE8})
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	return c.conn.Close()
}

// WSServer upgrades HTTP requests and hands websocket transports to handle.
type WSServer struct {
	Handle      func(*WSConn)
	CheckOrigin func(r *http.Request) bool
}

func (s *WSServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
		!strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade") {
		http.Error(w, "websocket upgrade required", http.StatusBadRequest)
		return
	}
	if r.Header.Get("Sec-WebSocket-Version") != "13" {
		http.Error(w, "unsupported websocket version", http.StatusUpgradeRequired)
		return
	}
	if s.CheckOrigin != nil && !s.CheckOrigin(r) {
		http.Error(w, "origin denied", http.StatusForbidden)
		return
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		http.Error(w, "missing Sec-WebSocket-Key", http.StatusBadRequest)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking unsupported", http.StatusInternalServerError)
		return
	}
	conn, brw, err := hj.Hijack()
	if err != nil {
		return
	}
	accept := base64.StdEncoding.EncodeToString(sha1Sum(key + wsGUID))
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	if _, err := conn.Write([]byte(resp)); err != nil {
		conn.Close()
		return
	}
	_ = conn.SetDeadline(time.Time{})
	ws := &WSConn{conn: conn, r: brw.Reader, w: bufio.NewWriter(conn), client: false}
	if s.Handle != nil {
		s.Handle(ws)
	}
}

func sha1Sum(s string) []byte {
	h := sha1.Sum([]byte(s))
	return h[:]
}

// DialWS connects to a ws:// or wss:// URL and completes the handshake.
func DialWS(ctx context.Context, rawURL string, tlsCfg *tls.Config) (*WSConn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	host := u.Host
	port := "80"
	secure := false
	switch u.Scheme {
	case "wss":
		secure, port = true, "443"
	case "ws":
	default:
		return nil, fmt.Errorf("unsupported scheme: %s", u.Scheme)
	}
	if h, p, err := net.SplitHostPort(host); err == nil {
		host, port = h, p
	}
	addr := net.JoinHostPort(host, port)
	d := net.Dialer{Timeout: 10 * time.Second}
	var conn net.Conn
	if secure {
		if tlsCfg == nil {
			tlsCfg = &tls.Config{ServerName: host}
		}
		conn, err = tls.DialWithDialer(&d, "tcp", addr, tlsCfg)
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, err
	}
	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		conn.Close()
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	path := u.RequestURI()
	req := "GET " + path + " HTTP/1.1\r\n" +
		"Host: " + u.Host + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\n" +
		"Sec-WebSocket-Version: 13\r\n\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: "GET"})
	if err != nil {
		conn.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		conn.Close()
		return nil, fmt.Errorf("websocket handshake: %s", resp.Status)
	}
	want := base64.StdEncoding.EncodeToString(sha1Sum(key + wsGUID))
	if resp.Header.Get("Sec-WebSocket-Accept") != want {
		conn.Close()
		return nil, fmt.Errorf("websocket: bad accept key")
	}
	return &WSConn{conn: conn, r: br, w: bufio.NewWriter(conn), client: true}, nil
}
