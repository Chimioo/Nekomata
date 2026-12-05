package gateway

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"time"

	"nekomata/api"
)

// FrameConn is the transport-facing subset the gateway needs (Plan 14 §3).
// transport.Transport satisfies it structurally.
type FrameConn interface {
	SendFrame(payload []byte) error
	RecvFrame() ([]byte, error)
	Close() error
	Kind() string
}

type connState struct {
	id          string
	initialized bool
	authed      bool
	out         chan []byte
	closed      chan struct{}
	closeOnce   sync.Once
}

const outBuffer = 512

func (s *Server) newConnState(id string) *connState {
	return &connState{id: id, out: make(chan []byte, outBuffer), closed: make(chan struct{})}
}

func (c *connState) stop() {
	c.closeOnce.Do(func() { close(c.closed) })
}

// Send enqueues a frame. control=true blocks until space; data may be dropped.
func (c *connState) send(frame []byte, control bool, ctx context.Context) {
	if control {
		select {
		case c.out <- frame:
		case <-c.closed:
		case <-ctx.Done():
		}
		return
	}
	select {
	case c.out <- frame:
	default: // data frame under backpressure: drop (snapshot reconnect covers it)
	}
}

// ServeConn runs the NMP connection lifecycle over one frame transport.
// It returns when the peer disconnects or ctx is cancelled.
func (s *Server) ServeConn(ctx context.Context, connID string, fc FrameConn) error {
	cs := s.newConnState(connID)
	s.conns.Store(connID, cs)
	return s.serveLoop(ctx, cs, fc)
}

// authExempt is the pre-authenticate allowlist from the shared method
// contract (api/methods.go); keep the wrapper for readability at the gate.
func authExempt(method string) bool { return api.IsAuthExempt(method) }

func resultOrError(res any, rpcErr *api.RPCError) any {
	if rpcErr != nil {
		return responseObj{Error: rpcErr}
	}
	return res
}

type responseObj struct {
	Result any
	Error  *api.RPCError
}

// responseFrame builds a JSON-RPC response frame.
func responseFrame(id string, payload any) []byte {
	resp := api.Response{JSONRPC: "2.0", ID: id}
	switch v := payload.(type) {
	case responseObj:
		resp.Result = v.Result
		resp.Error = v.Error
	case *api.RPCError:
		resp.Error = v
	default:
		resp.Result = payload
	}
	b, _ := json.Marshal(resp)
	return b
}

// deliver routes a Core event to the attached connection.
// Turn lifecycle, approval and thread membership events are global so a
// single-connection UI can track every parallel session's working/approval
// badge even when attached to a different thread. Per-thread content
// (item/delta, snapshots) stays filtered by subscription.
func (s *Server) deliver(connID, threadID, method string, params map[string]any) {
	if threadID != "" && !s.IsSubscribed(connID, threadID) && !isGlobalEvent(method) {
		return
	}
	s.mu.Lock()
	_, exists := s.scopes[connID]
	_, tracked := s.sessions[connID]
	s.mu.Unlock()
	if !exists && !tracked {
		// connection may be local with no explicit scope; still deliver if subscribed
	}
	n := api.Notification{JSONRPC: "2.0", Method: method, Params: params}
	b, _ := json.Marshal(n)
	control := isControlMethod(method)
	s.sendToConn(connID, b, control)
}

func (s *Server) sendToConn(connID string, frame []byte, control bool) {
	if v, ok := s.conns.Load(connID); ok {
		if cs, ok := v.(*connState); ok {
			cs.send(frame, control, context.Background())
		}
	}
}

// PublishEvent broadcasts an event to every connection attached to threadID
// (or all connections when threadID is empty). Turn lifecycle, approval and
// thread membership events always fan out to every connection so parallel
// sessions stay visible while the user views a different thread.
func (s *Server) PublishEvent(threadID, method string, params map[string]any) {
	s.metrics.RecordEvent(method)
	var conns []string
	if threadID == "" || isGlobalEvent(method) {
		s.conns.Range(func(k, _ any) bool {
			if id, ok := k.(string); ok {
				conns = append(conns, id)
			}
			return true
		})
	} else {
		s.mu.Lock()
		for cid, tid := range s.subs {
			if tid == threadID {
				conns = append(conns, cid)
			}
		}
		s.mu.Unlock()
	}
	for _, cid := range conns {
		s.deliver(cid, threadID, method, params)
	}
}

// isGlobalEvent reports lifecycle events that every connection must receive
// regardless of its attached thread (multi-session parallel badges).
func isGlobalEvent(method string) bool {
	if strings.HasPrefix(method, "turn/") || strings.HasPrefix(method, "approval/") {
		return true
	}
	return method == "thread/updated"
}

// Approvals exposes the gateway approval race for broker adapters.
func (s *Server) Approvals() *Approvals { return s.approvals }

// serveLoop is the body of ServeConn using an existing state.
func (s *Server) serveLoop(ctx context.Context, cs *connState, fc FrameConn) error {
	defer func() {
		s.conns.Delete(cs.id)
		cs.stop()
		s.RemoveConn(cs.id)
		if ac, ok := s.advanced(); ok {
			ac.Unsubscribe(cs.id)
		}
		_ = fc.Close()
	}()
	if ac, ok := s.advanced(); ok {
		ac.Subscribe(cs.id, func(threadID, method string, params map[string]any) {
			s.deliver(cs.id, threadID, method, params)
		})
	}
	writeErr := make(chan error, 1)
	go func() {
		for {
			select {
			case <-ctx.Done():
				writeErr <- ctx.Err()
				return
			case <-cs.closed:
				writeErr <- nil
				return
			case frame := <-cs.out:
				if err := fc.SendFrame(frame); err != nil {
					writeErr <- err
					return
				}
			}
		}
	}()
	windowStart := time.Now()
	methodCount := 0
	for {
		select {
		case err := <-writeErr:
			return err
		default:
		}
		line, err := fc.RecvFrame()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		var req api.Request
		if err := json.Unmarshal(line, &req); err != nil || req.JSONRPC != "2.0" {
			cs.send(responseFrame("", api.NewError(api.CodeParse, "invalid JSON-RPC frame", "invalid_config", false)), true, ctx)
			continue
		}
		if req.Method == "" {
			continue
		}
		if s.RateLimit > 0 {
			budget := s.RateLimit
			if s.local {
				// Loopback is same-machine trusted (Plan 14 §1) but not
				// infinite: 10x the remote budget absorbs UI bursts while
				// still bounding runaway loops.
				budget *= 10
			}
			if time.Since(windowStart) > time.Minute {
				windowStart = time.Now()
				methodCount = 0
			}
			methodCount++
			if methodCount > budget {
				cs.send(responseFrame(req.ID, api.NewError(api.CodeRateLimited, "rate limit exceeded", "rate_limited", true)), true, ctx)
				continue
			}
		}
		if !cs.initialized {
			if req.Method != "initialize" {
				cs.send(responseFrame(req.ID, api.NewError(api.CodeParse, "initialize required as first frame", "invalid_config", false)), true, ctx)
				continue
			}
			cs.initialized = true
		}
		if !s.local && !cs.authed && !authExempt(req.Method) {
			cs.send(responseFrame(req.ID, api.NewError(api.CodeAuth, "authentication required", "auth", false)), true, ctx)
			continue
		}
		if req.Method == "authenticate" {
			cs.authed = true
		}
		res, rpcErr := s.Dispatch(ctx, cs.id, req)
		if req.ID == "" && rpcErr == nil {
			continue
		}
		cs.send(responseFrame(req.ID, resultOrError(res, rpcErr)), true, ctx)
	}
}
