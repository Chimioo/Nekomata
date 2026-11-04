package gateway

import (
	"strings"
	"testing"
)

func frameFor(method, body string) []byte {
	return []byte(`{"method":"` + method + `","body":"` + body + `"}`)
}

func TestQueueControlPriority(t *testing.T) {
	var q SessionQueue
	if err := q.Push(frameFor("item/delta", "d1"), "item/delta"); err != nil {
		t.Fatal(err)
	}
	if err := q.Push(frameFor("approval/request", "c1"), "approval/request"); err != nil {
		t.Fatal(err)
	}
	f, ok := q.Pop()
	if !ok || !strings.Contains(string(f), "approval/request") {
		t.Fatalf("control must pop first: %s", f)
	}
	f, ok = q.Pop()
	if !ok || !strings.Contains(string(f), "d1") {
		t.Fatalf("data second: %s", f)
	}
	if _, ok := q.Pop(); ok {
		t.Fatal("queue must drain")
	}
}

func TestQueueDeltaMergeConservesBytes(t *testing.T) {
	var q SessionQueue
	a := frameFor("item/delta", "aaa")
	b := frameFor("item/delta", "bbb")
	if err := q.Push(a, "item/delta"); err != nil {
		t.Fatal(err)
	}
	if err := q.Push(b, "item/delta"); err != nil {
		t.Fatal(err)
	}
	if c, d := q.Len(); c != 0 || d != 1 {
		t.Fatalf("consecutive deltas must coalesce: %d %d", c, d)
	}
	f, _ := q.Pop()
	if len(f) != len(a)+1+len(b) {
		t.Fatalf("merged bytes must be conserved: %d != %d", len(f), len(a)+1+len(b))
	}
	if !strings.Contains(string(f), "aaa") || !strings.Contains(string(f), "bbb") {
		t.Fatalf("merged payload lost: %s", f)
	}
}

func TestQueueNoMergeAcrossMethods(t *testing.T) {
	var q SessionQueue
	if err := q.Push(frameFor("item/delta", "d"), "item/delta"); err != nil {
		t.Fatal(err)
	}
	if err := q.Push(frameFor("presence/update", "p"), "presence/update"); err != nil {
		t.Fatal(err)
	}
	if _, d := q.Len(); d != 2 {
		t.Fatalf("different methods must not merge: %d", d)
	}
}

func TestQueueQuotas(t *testing.T) {
	var q SessionQueue
	for i := 0; i < maxControl; i++ {
		if err := q.Push(frameFor("turn/started", "c"), "turn/started"); err != nil {
			t.Fatalf("control %d: %v", i, err)
		}
	}
	if err := q.Push(frameFor("turn/started", "overflow"), "turn/started"); err == nil {
		t.Fatal("control overflow must backpressure")
	}
	var q2 SessionQueue
	for i := 0; i < maxData+44; i++ {
		if err := q2.Push([]byte(`{"method":"item/completed","n":`+itoa(i)+`}`), "item/completed"); err != nil {
			t.Fatalf("data %d: %v", i, err)
		}
	}
	if _, d := q2.Len(); d != maxData {
		t.Fatalf("data capped at %d, got %d", maxData, d)
	}
	f, _ := q2.Pop()
	if !strings.Contains(string(f), `"n":44`) {
		t.Fatalf("oldest data must drop first: %s", f)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	s := ""
	for i > 0 {
		s = string(rune('0'+i%10)) + s
		i /= 10
	}
	return s
}
