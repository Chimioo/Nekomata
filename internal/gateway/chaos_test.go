package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"sync"
	"testing"
	"time"

	"nekomata/api"
	"nekomata/internal/agent"
	"nekomata/internal/ctxeng"
	"nekomata/internal/domain"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

// lossyConn is a deterministic faulty pipe (Plan 17 §5): the client→server
// direction is reliable; server→client frames are dropped/duplicated per the
// seeded rates. RecvFrame observes ctx so ServeConn always terminates.
type lossyConn struct {
	ctx        context.Context
	in         chan []byte
	out        chan []byte
	rng        *rand.Rand
	drop, dup  float64
}

func newLossyConn(ctx context.Context, seed int64, drop, dup float64) *lossyConn {
	return &lossyConn{
		ctx: ctx, in: make(chan []byte, 64), out: make(chan []byte, 4096),
		rng: rand.New(rand.NewSource(seed)), drop: drop, dup: dup,
	}
}

func (c *lossyConn) SendFrame(p []byte) error {
	if c.rng.Float64() < c.drop {
		return nil
	}
	cp := append([]byte(nil), p...)
	select {
	case c.out <- cp:
	case <-c.ctx.Done():
		return c.ctx.Err()
	}
	if c.rng.Float64() < c.dup {
		select {
		case c.out <- append([]byte(nil), p...):
		case <-c.ctx.Done():
		}
	}
	return nil
}

func (c *lossyConn) RecvFrame() ([]byte, error) {
	select {
	case p := <-c.in:
		return p, nil
	case <-c.ctx.Done():
		return nil, c.ctx.Err()
	}
}

func (c *lossyConn) Close() error { return nil }
func (c *lossyConn) Kind() string { return "lossy-test" }

// chaosClient matches responses by ID, tolerates duplicates and retries on
// loss — the same recovery posture as the real UIs (re-attach / re-read).
type chaosClient struct {
	conn    *lossyConn
	mu      sync.Mutex
	next    int
	pending map[string]chan map[string]any
	calls   int
}

func newChaosClient(conn *lossyConn, done chan struct{}) *chaosClient {
	c := &chaosClient{conn: conn, pending: map[string]chan map[string]any{}}
	go func() {
		for {
			select {
			case <-done:
				return
			case f := <-conn.out:
				var m map[string]any
				if err := json.Unmarshal(f, &m); err != nil {
					continue
				}
				id, _ := m["id"].(string)
				if id == "" {
					continue
				}
				c.mu.Lock()
				ch, ok := c.pending[id]
				if ok {
					delete(c.pending, id)
				}
				c.mu.Unlock()
				if ok {
					select {
					case ch <- m:
					default:
					}
				}
			}
		}
	}()
	return c
}

func (c *chaosClient) call(method string, params map[string]any) (map[string]any, *api.RPCError) {
	c.mu.Lock()
	c.next++
	c.calls++
	id := fmt.Sprintf("q-%d", c.next)
	ch := make(chan map[string]any, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	b, _ := json.Marshal(api.Request{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	select {
	case c.conn.in <- b:
	case <-c.conn.ctx.Done():
		return nil, api.NewError(api.CodeInternal, "closed", "internal", false)
	}
	select {
	case m := <-ch:
		if e, ok := m["error"].(map[string]any); ok && e != nil {
			code, _ := e["code"].(float64)
			msg, _ := e["message"].(string)
			return nil, api.NewError(int(code), msg, "remote", false)
		}
		res, _ := m["result"].(map[string]any)
		return res, nil
	case <-time.After(300 * time.Millisecond):
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, api.NewError(-32000, "timeout", "timeout", true)
	}
}

func seedChaosThread(t *testing.T, st store.Store, tid string, n int) {
	t.Helper()
	ctx := context.Background()
	turnA, turnB := "chaos-A", "chaos-B"
	for _, turn := range []string{turnA, turnB} {
		if err := st.CreateTurn(ctx, store.Turn{ID: turn, ThreadID: tid, Status: "completed", StartedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < n; i++ {
		turn := turnA
		if i >= n-4 {
			turn = turnB
		}
		kind, origin, role := domain.KindUserMessage, domain.OriginUser, domain.RoleUser
		if i%2 == 1 {
			kind, origin, role = domain.KindAssistantMessage, domain.OriginModel, domain.RoleAssistant
		}
		if _, err := st.AppendItem(ctx, store.Item{
			ThreadID: tid, TurnID: &turn, Kind: kind, Origin: origin,
			ModelRole: role, Vis: int(domain.VisModel | domain.VisUI), Status: "completed",
			Payload: map[string]any{"text": fmt.Sprintf("chaos line %d payload", i)},
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func canonItems(items []map[string]any) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		seq := int64(0)
		if f, ok := it["seq"].(float64); ok {
			seq = int64(f)
		}
		pay, _ := it["payload"].(map[string]any)
		text, _ := pay["text"].(string)
		kind, _ := it["kind"].(string)
		out = append(out, fmt.Sprintf("%d|%s|%s", seq, kind, text))
	}
	return out
}

// TestChaosAttachNoLossNoDup drives thread/attach + thread/read paging over a
// lossy link (Plan 17 §4/§5 pass criterion): any breakpoint resumes with zero
// loss and zero duplication; the reconstructed log hashes identically to a
// direct store read.
func TestChaosAttachNoLossNoDup(t *testing.T) {
	for _, cfg := range []struct {
		seed       int64
		drop, dup float64
	}{
		{1, 0.20, 0.15},
		{7, 0.35, 0.10},
		{42, 0.10, 0.30},
	} {
		t.Run(fmt.Sprintf("seed%d", cfg.seed), func(t *testing.T) {
			st, _ := store.OpenMemory()
			ctx := context.Background()
			_ = st.CreateProject(ctx, "p", "P", ".")
			tid := string(domain.NewID())
			_ = st.CreateThread(ctx, store.Thread{ID: tid, ProjectID: "p", Title: "t", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1})
			const K = 30
			seedChaosThread(t, st, tid, K)

			eng := ctxeng.New(st)
			hub := &provider.FakeHub{P: &provider.FakeProvider{Text: "hi"}}
			rt := agent.New(st, eng, hub, tool.NewStatic(nil, nil))
			gw := New(agent.NewService(rt))

			cctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			conn := newLossyConn(cctx, cfg.seed, cfg.drop, cfg.dup)
			done := make(chan struct{})
			defer close(done)
			serveErr := make(chan error, 1)
			go func() { serveErr <- gw.ServeConn(cctx, "chaos", conn) }()
			cli := newChaosClient(conn, done)

			call := func(method string, params map[string]any) map[string]any {
				t.Helper()
				for attempt := 0; attempt < 200; attempt++ {
					res, rpcErr := cli.call(method, params)
					if rpcErr == nil {
						return res
					}
					if rpcErr.Message == "timeout" {
						continue // frame lost on the wire: retry like a real UI
					}
					t.Fatalf("%s: %+v", method, rpcErr)
				}
				t.Fatalf("%s: too many timeouts", method)
				return nil
			}

			call("initialize", map[string]any{"protocol": api.Protocol})
			ar := call("thread/attach", map[string]any{"thread_id": tid, "after_seq": float64(0)})
			if int64(ar["last_seq"].(float64)) != K {
				t.Fatalf("attach last_seq: %+v", ar)
			}

			var collected []map[string]any
			var after float64
			for {
				res := call("thread/read", map[string]any{
					"thread_id": tid, "after_seq": after, "limit": float64(7),
				})
				rawItems, _ := res["items"].([]any)
				if len(rawItems) == 0 {
					break
				}
				for _, it := range rawItems {
					m, ok := it.(map[string]any)
					if !ok {
						t.Fatalf("item shape: %T", it)
					}
					collected = append(collected, m)
					after = m["seq"].(float64)
				}
				if len(rawItems) < 7 {
					break
				}
				if cli.calls > 1000 {
					t.Fatal("recovery is not converging")
				}
			}
			if len(collected) != K {
				t.Fatalf("loss/dup: got %d items, want %d", len(collected), K)
			}
			for i, m := range collected {
				if int64(m["seq"].(float64)) != int64(i+1) {
					t.Fatalf("gap/dup at %d: %+v", i, m["seq"])
				}
			}
			direct, _ := st.ListItems(ctx, tid, 0, 4000)
			var want []map[string]any
			for _, it := range direct {
				want = append(want, map[string]any{
					"seq": float64(it.Seq), "kind": it.Kind,
					"payload": map[string]any{"text": it.Payload["text"]},
				})
			}
			gotHash := sha256.Sum256([]byte(fmt.Sprintf("%q", canonItems(collected))))
			wantHash := sha256.Sum256([]byte(fmt.Sprintf("%q", canonItems(want))))
			if hex.EncodeToString(gotHash[:]) != hex.EncodeToString(wantHash[:]) {
				t.Fatal("reconstructed log hash differs from store")
			}
			cancel()
			<-serveErr
		})
	}
}
