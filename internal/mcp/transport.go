package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// JSON-RPC wire for the local transports (newline-delimited, 4MB cap).
const maxMsgBytes = 4 * 1024 * 1024

type rpcReq struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcResp struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// StdioClient spawns an MCP server subprocess (Plan 09 S1/S2).
// The child speaks newline-delimited JSON-RPC on stdin/stdout.
// Close kills the whole child (independent process group semantics on unix;
// on Windows it kills the direct child — documented limitation for M2).
type StdioClient struct {
	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   *bufio.Writer
	scanner *bufio.Scanner
	nextID  int64
	timeout time.Duration
	closed  bool
}

// StartStdio launches command with args/env/cwd and completes initialize.
func StartStdio(ctx context.Context, command string, args, env []string, cwd string, timeout time.Duration) (*StdioClient, error) {
	cmd := exec.CommandContext(ctx, command, args...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	if len(env) > 0 {
		cmd.Env = append(cmd.Environ(), env...)
	}
	return AttachStdio(ctx, cmd, timeout)
}

// AttachStdio wires pipes for an already-built command (tests inject the helper binary).
func AttachStdio(ctx context.Context, cmd *exec.Cmd, timeout time.Duration) (*StdioClient, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_ = cctx
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("mcp stdio start: %w", err)
	}
	c := &StdioClient{cmd: cmd, stdin: bufio.NewWriter(stdin), timeout: timeout}
	c.scanner = bufio.NewScanner(stdout)
	c.scanner.Buffer(make([]byte, 1024*1024), maxMsgBytes)
	// initialize handshake (fail fast: bad server => failed, no hang)
	initCtx, initCancel := context.WithTimeout(ctx, timeout)
	defer initCancel()
	if err := c.callRaw(initCtx, "initialize", map[string]any{"protocol": "mcp/1.0"}); err != nil {
		_ = cmd.Process.Kill()
		return nil, fmt.Errorf("mcp initialize: %w (stderr: %s)", err, strings.TrimSpace(errBuf.String()))
	}
	return c, nil
}

func (c *StdioClient) callRaw(ctx context.Context, method string, params any) error {
	type res struct {
		raw json.RawMessage
		err error
	}
	ch := make(chan res, 1)
	go func() {
		raw, err := c.roundTrip(method, params)
		ch <- res{raw, err}
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case r := <-ch:
		return r.err
	}
}

func (c *StdioClient) roundTrip(method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, fmt.Errorf("stdio closed")
	}
	c.nextID++
	body, _ := json.Marshal(rpcReq{JSONRPC: "2.0", ID: c.nextID, Method: method, Params: params})
	body = append(body, 10)
	c.stdin.Write(body)
	if err := c.stdin.Flush(); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(c.timeout)
	for {
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("mcp call timeout: %s", method)
		}
		if !c.scanner.Scan() {
			if err := c.scanner.Err(); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("mcp EOF")
		}
		line := bytes.TrimSpace(c.scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		if bytes.HasPrefix(line, []byte(`{"method":`)) {
			continue // server notification (e.g. list_changed); Refresh polls explicitly
		}
		var resp rpcResp
		if err := json.Unmarshal(line, &resp); err != nil {
			continue // tolerate malformed line, keep waiting for our id
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("mcp %d: %s", resp.Error.Code, resp.Error.Message)
		}
		return resp.Result, nil
	}
}

// ListTools implements Client (tools/list).
func (c *StdioClient) ListTools(ctx context.Context) ([]ToolDef, error) {
	raw, err := c.roundTripCtx(ctx, "tools/list", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Tools []ToolDef `json:"tools"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.Tools, nil
}

// CallTool implements Client (tools/call).
func (c *StdioClient) CallTool(ctx context.Context, name string, args string) (string, error) {
	raw, err := c.roundTripCtx(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return "", err
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return string(raw), nil
	}
	return out.Text, nil
}

func (c *StdioClient) roundTripCtx(ctx context.Context, method string, params any) (json.RawMessage, error) {
	type res struct {
		raw json.RawMessage
		err error
	}
	ch := make(chan res, 1)
	go func() {
		raw, err := c.roundTrip(method, params)
		ch <- res{raw, err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		return r.raw, r.err
	}
}

// Close kills the child.
func (c *StdioClient) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.cmd != nil && c.cmd.Process != nil {
		return c.cmd.Process.Kill()
	}
	return nil
}

// HTTPClient speaks streamable HTTP (plain JSON-RPC POST; SSE fallback in M2).
type HTTPClient struct {
	URL     string
	Headers map[string]string
	HTTP    *http.Client
	Timeout time.Duration
}

func (c *HTTPClient) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 60 * time.Second
}

func (c *HTTPClient) post(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := 1
	body, _ := json.Marshal(rpcReq{JSONRPC: "2.0", ID: int64(id), Method: method, Params: params})
	cctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, "POST", c.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range c.Headers {
		req.Header.Set(k, v)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var rr rpcResp
	if err := json.NewDecoder(resp.Body).Decode(&rr); err != nil {
		return nil, err
	}
	if rr.Error != nil {
		return nil, fmt.Errorf("mcp %d: %s", rr.Error.Code, rr.Error.Message)
	}
	return rr.Result, nil
}

// ListTools implements Client.
func (c *HTTPClient) ListTools(ctx context.Context) ([]ToolDef, error) {
	raw, err := c.post(ctx, "tools/list", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Tools []ToolDef `json:"tools"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.Tools, nil
}

// CallTool implements Client.
func (c *HTTPClient) CallTool(ctx context.Context, name string, args string) (string, error) {
	raw, err := c.post(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return "", err
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return string(raw), nil
	}
	return out.Text, nil
}
