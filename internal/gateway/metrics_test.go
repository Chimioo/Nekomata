package gateway

import (
	"context"
	"testing"

	"nekomata/api"
)

// TestGatewayMetrics wires the Plan 15 §1 in-process recorder: every dispatch
// (including scope denials) and every fanned-out event is counted, and the
// aggregates are visible read-only via system/info.
func TestGatewayMetrics(t *testing.T) {
	gw := New(stubCore{})
	ctx := context.Background()
	mk := func(method string) api.Request {
		return api.Request{JSONRPC: "2.0", ID: "1", Method: method, Params: map[string]any{}}
	}
	if _, rpcErr := gw.Dispatch(ctx, "c1", mk("system/ping")); rpcErr != nil {
		t.Fatalf("ping: %v", rpcErr)
	}
	if _, rpcErr := gw.Dispatch(ctx, "c1", mk("nope/nope")); rpcErr == nil {
		t.Fatal("unknown method must error")
	}
	remote := NewRemote(stubCore{})
	if _, rpcErr := remote.Dispatch(ctx, "anon", mk("thread/list")); rpcErr == nil {
		t.Fatal("remote thread/list must be scope-denied")
	}
	remote.PublishEvent("th", "item/completed", map[string]any{"thread": "th"})
	remote.PublishEvent("th", "item/completed", map[string]any{"thread": "th"})

	snap := remote.Metrics()
	methods, _ := snap["methods"].(map[string]any)
	if _, ok := methods["thread/list"]; !ok {
		t.Fatalf("denied calls must be recorded: %+v", methods)
	}
	if tl, _ := methods["thread/list"].(map[string]any); tl["errors"] != int64(1) {
		t.Fatalf("denied call counts as error: %+v", tl)
	}
	events, _ := snap["events"].(map[string]any)
	if events["item/completed"] != int64(2) {
		t.Fatalf("events: %+v", events)
	}
	// system/info surfaces the same snapshot read-only.
	res, rpcErr := gw.Dispatch(ctx, "c1", mk("system/info"))
	if rpcErr != nil {
		t.Fatalf("info: %v", rpcErr)
	}
	info := res.(map[string]any)
	mm, _ := info["metrics"].(map[string]any)
	got, _ := mm["methods"].(map[string]any)
	if _, ok := got["system/ping"]; !ok {
		t.Fatalf("system/info must carry metrics: %+v", info["metrics"])
	}
}
