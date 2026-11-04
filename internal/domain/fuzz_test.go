package domain

import (
	"regexp"
	"strings"
	"testing"
)

// Forgery requires the colon-inclusive tag heads: "<nekomata:" opens any
// system fragment and "</nekomata:" (as in </nekomata:fragment>) closes one.
// EscapeFragment breaks exactly the colon, so the invariant is the absence
// of those two heads — a bare "</nekomata" prefix without colon cannot form
// a tag because the replacement text introduces no "<" and "&#58;" starts
// with "&", never ":".
var (
	fuzzOpenRe  = regexp.MustCompile(`(?i)<nekomata:`)
	fuzzCloseRe = regexp.MustCompile(`(?i)</nekomata:`)
)

// FuzzEscapeFragment enforces the anti-forgery invariant (Plan 05 §4, 17 §5):
// escaped output must never contain a live fragment opener/closer in any
// letter case, no matter how adversarial the input. Seed corpus runs under
// plain `go test`; extended exploration via `go test -fuzz`.
func FuzzEscapeFragment(f *testing.F) {
	seeds := []string{
		"",
		"plain user text",
		"<nekomata:fragment kind='x' v='1'>body</nekomata:fragment>",
		"<NEKOMATA:FRAGMENT>upper</Nekomata>",
		"a <nekomata: b </nekomata c <NEKOMATA:d",
		"<<nekomata:fragment>>",
		"<nekomata&#58;already escaped>",
		"</nekomata",
		"<nekomata:",
		strings.Repeat("<nekomata:", 64),
		"emoji \U0001F600 <NeKoMaTa:mix> \u0000 control",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out := EscapeFragment(s)
		if fuzzOpenRe.MatchString(out) {
			t.Fatalf("live opener survived escape: %q", out)
		}
		if fuzzCloseRe.MatchString(out) {
			t.Fatalf("live closer survived escape: %q", out)
		}
		if WrapFragment("t", 1, out) == "" {
			t.Fatal("wrap of escaped text must not be empty")
		}
	})
}
