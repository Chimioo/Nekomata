package transport

import (
	"testing"
)

// FaultTransport is the chaos harness (Plan 17 §5): seeded, deterministic,
// control-frame immune. These properties pin the contract the gateway chaos
// test relies on.
func TestFaultDeterminism(t *testing.T) {
	run := func() []string {
		ft := NewFaultTransport(Faults{DropRate: 0.3, DupRate: 0.3, Reorder: true, Seed: 42})
		for _, p := range []string{"a", "b", "c", "d", "e", "f"} {
			if err := ft.SendFrame([]byte(`{"data":"` + p + `"}`)); err != nil {
				t.Fatal(err)
			}
		}
		ft.Close()
		var got []string
		for {
			f, err := ft.RecvFrame()
			if err != nil {
				break
			}
			got = append(got, string(f))
		}
		return got
	}
	a, b := run(), run()
	if len(a) != len(b) {
		t.Fatalf("seeded runs must agree: %d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("seeded runs must agree at %d", i)
		}
	}
}

func TestFaultControlImmunity(t *testing.T) {
	ft := NewFaultTransport(Faults{DropRate: 1.0, DupRate: 1.0, Reorder: true, Seed: 7})
	control := []string{
		`{"method":"approval/request","id":"1"}`,
		`{"method":"turn/started"}`,
		`{"method":"elicit/request"}`,
	}
	for _, c := range control {
		if err := ft.SendFrame([]byte(c)); err != nil {
			t.Fatal(err)
		}
	}
	if err := ft.SendFrame([]byte(`{"data":"drop-me"}`)); err != nil {
		t.Fatal(err)
	}
	ft.Close()
	counts := map[string]int{}
	for {
		f, err := ft.RecvFrame()
		if err != nil {
			break
		}
		counts[string(f)]++
	}
	for _, c := range control {
		if counts[c] != 1 {
			t.Fatalf("control frame must arrive exactly once: %q x%d", c, counts[c])
		}
	}
	if counts[`{"data":"drop-me"}`] != 0 {
		t.Fatal("data frame must drop at DropRate=1")
	}
}

func TestFaultDupAndMultiset(t *testing.T) {
	ft := NewFaultTransport(Faults{DropRate: 0, DupRate: 1.0, Seed: 3})
	frames := []string{`{"data":"1"}`, `{"data":"2"}`, `{"data":"3"}`}
	for _, f := range frames {
		if err := ft.SendFrame([]byte(f)); err != nil {
			t.Fatal(err)
		}
	}
	ft.Close()
	counts := map[string]int{}
	total := 0
	for {
		f, err := ft.RecvFrame()
		if err != nil {
			break
		}
		counts[string(f)]++
		total++
	}
	if total != 6 {
		t.Fatalf("DupRate=1 must double every data frame, got %d", total)
	}
	for _, f := range frames {
		if counts[f] != 2 {
			t.Fatalf("%s x%d, want x2", f, counts[f])
		}
	}
}
