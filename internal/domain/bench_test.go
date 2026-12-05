package domain

import "testing"

// These guard the projection hot path: every model-visible message is
// fragment-escaped and wrapped on each BuildRequest. Plain text must stay
// allocation-free in EscapeFragment, and WrapFragment must remain a single
// string build rather than fmt.Sprintf.
func BenchmarkEscapeFragmentPlain(b *testing.B) {
	s := "a normal assistant message with code and prose, no angle brackets"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if EscapeFragment(s) != s {
			b.Fatal("plain text must pass through unchanged")
		}
	}
}

func BenchmarkEscapeFragmentTagged(b *testing.B) {
	s := "before <nekomata:fragment kind='x'> body </NEKOMATA:FRAGMENT> after"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if EscapeFragment(s) == s {
			b.Fatal("tagged text must be escaped")
		}
	}
}

func BenchmarkWrapFragment(b *testing.B) {
	body := "project instructions with a little text"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = WrapFragment("project_instructions", 1, body)
	}
}
