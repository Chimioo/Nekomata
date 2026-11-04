package config

import (
	"strings"
	"testing"
)

// FuzzDecodeTOML (Plan 17 §5: config/TOML fuzz): malformed configuration
// text must surface as an error, never as a panic or a nil map that would
// crash the four-layer merge.
func FuzzDecodeTOML(f *testing.F) {
	seeds := []string{
		"",
		"[permissions]\nmode = \"readonly\"\n",
		"[memory]\nenabled = true\ntop_k = 3\n",
		"[[hooks]]\nname = \"h\"\n",
		"[a.b.c]\nkey = 1\n",
		"key = \"unterminated\n",
		"[[unclosed\n",
		"[bad\ndup = 1\ndup = 2\n",
		"key = [1, 2,\n",
		"key = {a = 1\n",
		"= novalue\n",
		"[table]\nkey = \"va\\\"l\"\n",
		strings.Repeat("[a]\n", 100),
		strings.Repeat("k = \"v\"\n", 500),
		"key = 99999999999999999999999999\n",
		"# only a comment\n",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		m, err := decodeTOML(s)
		if err != nil {
			return
		}
		if m == nil {
			t.Fatal("successful decode must yield a non-nil map")
		}
	})
}
