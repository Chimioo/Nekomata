package ctxeng

import (
	"testing"

	"nekomata/internal/store"
)

func TestBuildRequestSessionID(t *testing.T) {
	st, _ := store.OpenMemory()
	e := New(st)
	req, err := e.BuildRequest("th-9", nil, BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if req.Meta["session_id"] != "th-9" {
		t.Fatalf("session_id must be the thread id: %+v", req.Meta)
	}
}
