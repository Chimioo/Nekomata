package skill

import (
	"strings"
	"testing"
)

// FuzzFrontmatter (Plan 17 §5: SKILL frontmatter fuzz): malformed headers
// must degrade to broken=false-armed skill metadata, never panic. Accepted
// headers always split into a body that is a verbatim suffix of the input.
func FuzzFrontmatter(f *testing.F) {
	seeds := []string{
		"---\nname: pdf-fill\ndescription: Fill forms\n---\nbody text",
		"---\nname: x\n---\n",
		"no frontmatter at all",
		"---\nunterminated",
		"---\nbad line without colon\n---\nbody",
		"---\n# comment only\n---\nbody",
		"---\nname: 'quoted'\ndescription: \"dq\"\n---\n",
		"---\ndependencies: [a, b]\n---\nbody",
		"---\r\nname: crlf\r\n---\r\nbody",
		strings.Repeat("---\nkey: value\n", 50) + "---\nbody",
		"----\nname: x\n----\nbody",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		fm, body, ok := frontmatter(raw)
		if !ok {
			if strings.HasPrefix(raw, "---") && strings.Contains(raw[3:], "\n---") {
				// A well-delimited header may still fail on a bad line; the
				// only hard rejection is a missing delimiter.
				t.Logf("delimited but rejected: %q", raw)
			}
			return
		}
		if !strings.HasSuffix(raw, body) {
			t.Fatalf("body must be a verbatim suffix: %q", raw)
		}
		for k := range fm {
			if strings.Contains(k, "\n") {
				t.Fatalf("key must be single-line: %q", k)
			}
		}
	})
}
