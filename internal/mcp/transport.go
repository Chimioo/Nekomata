package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"time"

	nex "nekomata/internal/exec"
	"nekomata/internal/obs"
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
	nex.HideWindow(cmd)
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
	if err := c.callRaw(initCtx, "initialize", map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "nekomata", "version": "0.3.0"}}); err != nil {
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

// ListResources implements ResourceClient (resources/list).
func (c *StdioClient) ListResources(ctx context.Context) ([]ResourceDef, error) {
	raw, err := c.roundTripCtx(ctx, "resources/list", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Resources []ResourceDef `json:"resources"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.Resources, nil
}

// ReadResource implements ResourceClient (resources/read).
func (c *StdioClient) ReadResource(ctx context.Context, uri string) (string, error) {
	raw, err := c.roundTripCtx(ctx, "resources/read", map[string]any{"uri": uri})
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

// ListPrompts implements PromptClient (prompts/list).
func (c *StdioClient) ListPrompts(ctx context.Context) ([]PromptDef, error) {
	raw, err := c.roundTripCtx(ctx, "prompts/list", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Prompts []PromptDef `json:"prompts"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.Prompts, nil
}

// GetPrompt implements PromptClient (prompts/get).
func (c *StdioClient) GetPrompt(ctx context.Context, name string, args string) (string, error) {
	raw, err := c.roundTripCtx(ctx, "prompts/get", map[string]any{"name": name, "arguments": args})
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

// HTTPClient speaks MCP streamable HTTP: initialize/session, JSON or SSE
// responses (Plan 09 §1).
type HTTPClient struct {
	URL     string
	Headers map[string]string
	HTTP    *http.Client
	Timeout time.Duration

	mu        sync.Mutex
	sessionID string
	nextID    int64
	initOnce  sync.Once
	initErr   error
}

func (c *HTTPClient) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 60 * time.Second
}

func (c *HTTPClient) ensureInit(ctx context.Context) error {
	c.initOnce.Do(func() {
		c.mu.Lock()
		params := map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "nekomata", "version": "0.3.0"},
		}
		c.mu.Unlock()
		c.initErr = func() error {
			_, err := c.postOnce(ctx, "initialize", params)
			return err
		}()
		if c.initErr == nil {
			_ = c.notify(ctx, "notifications/initialized", map[string]any{})
		}
	})
	return c.initErr
}

func (c *HTTPClient) notify(ctx context.Context, method string, params any) error {
	if c.HTTP == nil {
		if err := checkMCPURL(ctx, c.URL); err != nil {
			return err
		}
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	cctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, "POST", c.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	c.setHeaders(req)
	resp, err := c.doer().Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func (c *HTTPClient) doer() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return obs.NewSSRFClient(60*time.Second, true)
}

func checkMCPURL(ctx context.Context, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("bad mcp url")
	}
	// MCP servers are user-configured; local loopback stays usable, but LAN
	// and cloud-metadata targets are denied (SSRF protection).
	return obs.CheckOutboundHost(ctx, u.Hostname(), true)
}

// SetAuthHeader replaces the Authorization header on live requests
// (OAuth token install without reconnect, Plan 09 §6).
func (c *HTTPClient) SetAuthHeader(value string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Headers == nil {
		c.Headers = map[string]string{}
	}
	c.Headers["Authorization"] = value
}

func (c *HTTPClient) setHeaders(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range c.Headers {
		req.Header.Set(k, v)
	}
	c.mu.Lock()
	sid := c.sessionID
	c.mu.Unlock()
	if sid != "" {
		req.Header.Set("Mcp-Session-Id", sid)
	}
}

func (c *HTTPClient) post(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if method != "initialize" {
		if err := c.ensureInit(ctx); err != nil {
			return nil, err
		}
	}
	return c.postOnce(ctx, method, params)
}

func (c *HTTPClient) postOnce(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if c.HTTP == nil {
		if err := checkMCPURL(ctx, c.URL); err != nil {
			return nil, err
		}
	}
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.mu.Unlock()
	body, _ := json.Marshal(rpcReq{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	cctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, "POST", c.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	c.setHeaders(req)
	resp, err := c.doer().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		c.mu.Lock()
		c.sessionID = sid
		c.mu.Unlock()
	}
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		return json.RawMessage("{}"), nil
	}
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
		return nil, fmt.Errorf("mcp http %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	ct := resp.Header.Get("Content-Type")
	if strings.Contains(ct, "text/event-stream") {
		return readSSEResult(resp.Body, id)
	}
	var rr rpcResp
	if err := json.NewDecoder(resp.Body).Decode(&rr); err != nil {
		return nil, err
	}
	if rr.Error != nil {
		return nil, fmt.Errorf("mcp %d: %s", rr.Error.Code, rr.Error.Message)
	}
	return rr.Result, nil
}

// readSSEResult scans an SSE body for the JSON-RPC response with our id.
func readSSEResult(body io.Reader, id int64) (json.RawMessage, error) {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 256*1024), maxMsgBytes)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var env struct {
			ID     *int64          `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(data), &env) != nil {
			continue
		}
		if env.ID != nil && *env.ID == id {
			if env.Error != nil {
				return nil, fmt.Errorf("mcp %d: %s", env.Error.Code, env.Error.Message)
			}
			return env.Result, nil
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("mcp: no response for id %d", id)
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

// ListResources implements ResourceClient.
func (c *HTTPClient) ListResources(ctx context.Context) ([]ResourceDef, error) {
	raw, err := c.post(ctx, "resources/list", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Resources []ResourceDef `json:"resources"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.Resources, nil
}

// ReadResource implements ResourceClient.
func (c *HTTPClient) ReadResource(ctx context.Context, uri string) (string, error) {
	raw, err := c.post(ctx, "resources/read", map[string]any{"uri": uri})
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

// ListPrompts implements PromptClient.
func (c *HTTPClient) ListPrompts(ctx context.Context) ([]PromptDef, error) {
	raw, err := c.post(ctx, "prompts/list", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Prompts []PromptDef `json:"prompts"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.Prompts, nil
}

// GetPrompt implements PromptClient.
func (c *HTTPClient) GetPrompt(ctx context.Context, name string, args string) (string, error) {
	raw, err := c.post(ctx, "prompts/get", map[string]any{"name": name, "arguments": args})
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
