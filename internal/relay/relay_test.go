package relay

import (
	"testing"
	"time"
)

func TestPushPull(t *testing.T) {
	r := NewRouter()
	if err := r.Push("core1", []byte("f1")); err != nil {
		t.Fatal(err)
	}
	if err := r.Push("core1", []byte("f2")); err != nil {
		t.Fatal(err)
	}
	if n := r.Pending("core1"); n != 2 {
		t.Fatalf("pending=%d", n)
	}
	got := r.Pull("core1")
	if len(got) != 2 || string(got[0]) != "f1" {
		t.Fatalf("pull wrong: %q", got)
	}
	if n := r.Pending("core1"); n != 0 {
		t.Fatal("drain failed")
	}
}

func TestIsolationAndTTL(t *testing.T) {
	r := NewRouter()
	base := time.Now()
	r.now = func() time.Time { return base }
	_ = r.Push("a", []byte("x"))
	if n := r.Pending("b"); n != 0 {
		t.Fatal("core isolation violated")
	}
	r.now = func() time.Time { return base.Add(61 * time.Second) }
	if got := r.Pull("a"); len(got) != 0 {
		t.Fatal("expired frames must drop")
	}
}

func TestBoundedBuffer(t *testing.T) {
	r := NewRouter()
	r.BufSize = 4
	for i := 0; i < 10; i++ {
		_ = r.Push("c", []byte{byte(i)})
	}
	if n := r.Pending("c"); n != 4 {
		t.Fatalf("buffer must bound, got %d", n)
	}
}
