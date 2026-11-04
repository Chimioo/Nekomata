package transport

import (
	"encoding/json"
	"fmt"

	"nekomata/api"
)

// Codec validates and converts single NMP frames (see Plan 01 S10).
// Transport defines SendFrame(Payload)/RecvFrame() single-frame semantics.

func EncodeRequest(id, method string, params map[string]any) ([]byte, error) {
	if params == nil {
		params = map[string]any{}
	}
	r := api.Request{JSONRPC: "2.0", ID: id, Method: method, Params: params}
	b, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	if len(b) > api.DefaultLimits().MaxFrameBytes {
		return nil, fmt.Errorf("frame too large: %d", len(b))
	}
	return append(b, '\n'), nil
}

func DecodeRequest(line []byte) (api.Request, error) {
	var r api.Request
	if err := json.Unmarshal(line, &r); err != nil {
		return r, err
	}
	if r.JSONRPC != "2.0" {
		return r, fmt.Errorf("bad jsonrpc version: %s", r.JSONRPC)
	}
	if r.Method == "" {
		return r, fmt.Errorf("method required")
	}
	return r, nil
}

func EncodeResponse(id string, result any) []byte {
	r := api.Response{JSONRPC: "2.0", ID: id, Result: result}
	b, _ := json.Marshal(r)
	return append(b, '\n')
}

func EncodeError(id string, code int, message, kind string, retryable bool) []byte {
	r := api.Response{JSONRPC: "2.0", ID: id, Error: api.NewError(code, message, kind, retryable)}
	b, _ := json.Marshal(r)
	return append(b, '\n')
}

// InprocConn is a synchronous in-process channel pair for M0 tests.
type InprocConn struct {
	ch chan []byte
}

func NewInprocConn() *InprocConn    { return &InprocConn{ch: make(chan []byte, 1024)} }
func (c *InprocConn) Send(b []byte) { c.ch <- b }
func (c *InprocConn) Recv() []byte  { return <-c.ch }
