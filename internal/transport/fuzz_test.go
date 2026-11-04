package transport

import (
	"strings"
	"testing"
)

// FuzzDecodeRequest (Plan 17 §5): arbitrary wire bytes must never panic the
// NMP frame codec; accepted frames always carry version 2.0 and a method.
func FuzzDecodeRequest(f *testing.F) {
	seeds := []string{
		`{"jsonrpc":"2.0","id":"1","method":"system/ping","params":{}}` + "\n",
		`{"jsonrpc":"2.0","id":"x","method":"thread/read"}`,
		`{"jsonrpc":"1.0","id":"1","method":"m"}`,
		`{"jsonrpc":"2.0","id":"1"}`,
		`not json`,
		``,
		"\x00\xff\xfe garbage",
		`{"jsonrpc":"2.0","id":"1","method":"m","params":{"nested":[1,{"a":null}]}}`,
		strings.Repeat(`{"jsonrpc":"2.0","id":"`, 100),
		`{"jsonrpc":"2.0","id":"1","method":"m","params":` + strings.Repeat("[", 500),
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		r, err := DecodeRequest([]byte(s))
		if err != nil {
			return
		}
		if r.JSONRPC != "2.0" || r.Method == "" {
			t.Fatalf("accepted invalid frame: %+v", r)
		}
		// Round-trip: accepted wire must re-encode and decode cleanly
		// (oversize frames are legitimately rejected by the encoder cap).
		enc, err := EncodeRequest(r.ID, r.Method, r.Params)
		if err != nil {
			if strings.Contains(err.Error(), "frame too large") {
				return
			}
			t.Fatalf("accepted frame must re-encode: %v", err)
		}
		if _, err := DecodeRequest(enc); err != nil {
			t.Fatalf("re-encoded frame must decode: %v", err)
		}
	})
}
