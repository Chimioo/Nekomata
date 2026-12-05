package snapshot

import (
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	// DefaultContextLines is the standard unified diff context size.
	DefaultContextLines = 3
	// MaxDiffBytes caps in-memory line diffing to keep large files fast.
	MaxDiffBytes = 512 * 1024
	// maxMyersEdit caps O(ND) Myers search before falling back to a replace hunk.
	maxMyersEdit = 4096
)

// DiffStatus describes how a file changed between two states.
type DiffStatus string

const (
	StatusAdded    DiffStatus = "added"
	StatusModified DiffStatus = "modified"
	StatusDeleted  DiffStatus = "deleted"
	StatusRenamed  DiffStatus = "renamed"
)

// LineKind classifies a line inside a diff hunk.
type LineKind string

const (
	LineContext  LineKind = "context"
	LineAddition LineKind = "addition"
	LineDeletion LineKind = "deletion"
)

// DiffLine is a single line in a unified diff hunk.
type DiffLine struct {
	Kind    LineKind `json:"kind"`
	OldLine int      `json:"old_line,omitempty"`
	NewLine int      `json:"new_line,omitempty"`
	Content string   `json:"content"`
}

// Hunk is a contiguous block of changes with surrounding context.
type Hunk struct {
	Header   string     `json:"header"`
	OldStart int        `json:"old_start"`
	OldCount int        `json:"old_count"`
	NewStart int        `json:"new_start"`
	NewCount int        `json:"new_count"`
	Lines    []DiffLine `json:"lines"`
}

// FileDiff holds the structured and unified-diff representation for one file.
type FileDiff struct {
	Path      string     `json:"path"`
	OldPath   string     `json:"old_path,omitempty"`
	Status    DiffStatus `json:"status"`
	Additions int        `json:"additions"`
	Deletions int        `json:"deletions"`
	IsBinary  bool       `json:"is_binary"`
	Hunks     []Hunk     `json:"hunks,omitempty"`
	Diff      string     `json:"diff"`
}

// IsBinaryBytes reports whether data should be treated as binary (or exceeds MaxDiffBytes).
func IsBinaryBytes(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	if len(data) > MaxDiffBytes {
		return true
	}
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	if !utf8.Valid(sample) {
		// Allow a trailing partial UTF-8 rune at the 8KB cut boundary.
		trimmed := sample
		for i := 0; i < 3 && len(trimmed) > 0; i++ {
			trimmed = trimmed[:len(trimmed)-1]
			if utf8.Valid(trimmed) {
				return false
			}
		}
		return true
	}
	return false
}

// splitLines splits text into lines after normalizing CRLF -> LF.
// A trailing newline does not produce an extra empty line.
func splitLines(data []byte) (lines []string, hasTrailingLF bool) {
	if len(data) == 0 {
		return nil, true
	}
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	hasTrailingLF = strings.HasSuffix(s, "\n")
	if hasTrailingLF {
		s = s[:len(s)-1]
	}
	if s == "" && hasTrailingLF {
		// Single empty line ("\n")
		return []string{""}, true
	}
	if s == "" {
		return nil, false
	}
	return strings.Split(s, "\n"), hasTrailingLF
}

// hashLines computes 64-bit FNV-1a hashes for fast line equality checks.
func hashLines(lines []string) []uint64 {
	out := make([]uint64, len(lines))
	for i, s := range lines {
		var h uint64 = 14695981039346656037
		for j := 0; j < len(s); j++ {
			h ^= uint64(s[j])
			h *= 1099511628211
		}
		out[i] = h
	}
	return out
}

type editOp uint8

const (
	opEqual editOp = iota
	opDelete
	opInsert
)

type editStep struct {
	op     editOp
	oldIdx int
	newIdx int
}

// ComputeFileDiff computes a structured and unified diff between oldData and newData.
func ComputeFileDiff(oldPath, newPath string, status DiffStatus, oldData, newData []byte, contextLines int) FileDiff {
	if contextLines < 0 {
		contextLines = DefaultContextLines
	}
	displayPath := newPath
	if displayPath == "" {
		displayPath = oldPath
	}
	fd := FileDiff{
		Path:   displayPath,
		Status: status,
	}
	if oldPath != "" && newPath != "" && oldPath != newPath {
		fd.OldPath = oldPath
	}

	if IsBinaryBytes(oldData) || IsBinaryBytes(newData) {
		fd.IsBinary = true
		aName := "a/" + displayPath
		bName := "b/" + displayPath
		if status == StatusAdded {
			aName = "/dev/null"
		} else if status == StatusDeleted {
			bName = "/dev/null"
		} else if fd.OldPath != "" {
			aName = "a/" + fd.OldPath
		}
		fd.Diff = fmt.Sprintf("diff --git a/%s b/%s\nBinary files %s and %s differ", displayPath, displayPath, aName, bName)
		return fd
	}

	if bytes.Equal(oldData, newData) && fd.OldPath == "" {
		return fd
	}

	oldLines, oldLF := splitLines(oldData)
	newLines, newLF := splitLines(newData)

	// Fast common prefix & suffix trimming.
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	if prefix == len(oldLines) && prefix == len(newLines) && fd.OldPath == "" {
		return fd
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix &&
		oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}

	midOld := oldLines[prefix : len(oldLines)-suffix]
	midNew := newLines[prefix : len(newLines)-suffix]
	if len(midOld) == 0 && len(midNew) == 0 {
		fd.Diff = formatUnifiedDiff(displayPath, fd.OldPath, status, nil, oldLF, newLF, len(oldLines), len(newLines))
		return fd
	}

	// Only keep up to contextLines of the common prefix/suffix (plus 1 anchor
	// when contextLines == 0 so nextOldLine/nextNewLine remain accurate).
	keepPrefix := contextLines
	if keepPrefix == 0 && prefix > 0 {
		keepPrefix = 1
	}
	if keepPrefix > prefix {
		keepPrefix = prefix
	}
	keepSuffix := contextLines
	if keepSuffix > suffix {
		keepSuffix = suffix
	}

	midOps := myersDiff(midOld, midNew)
	ops := make([]editStep, 0, keepPrefix+len(midOps)+keepSuffix)
	for i := prefix - keepPrefix; i < prefix; i++ {
		ops = append(ops, editStep{op: opEqual, oldIdx: i, newIdx: i})
	}
	for _, st := range midOps {
		ops = append(ops, editStep{
			op:     st.op,
			oldIdx: st.oldIdx + prefix,
			newIdx: st.newIdx + prefix,
		})
	}

	oldTailStart := len(oldLines) - suffix
	newTailStart := len(newLines) - suffix
	for i := 0; i < keepSuffix; i++ {
		ops = append(ops, editStep{op: opEqual, oldIdx: oldTailStart + i, newIdx: newTailStart + i})
	}

	// Group edit steps into hunks with contextLines.
	hunks := buildHunks(ops, oldLines, newLines, contextLines)
	for _, h := range hunks {
		for _, l := range h.Lines {
			switch l.Kind {
			case LineAddition:
				fd.Additions++
			case LineDeletion:
				fd.Deletions++
			}
		}
	}
	fd.Hunks = hunks
	fd.Diff = formatUnifiedDiff(displayPath, fd.OldPath, status, hunks, oldLF, newLF, len(oldLines), len(newLines))
	return fd
}

// myersDiff computes the shortest edit script for two line slices.
func myersDiff(a, b []string) []editStep {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil
	}
	if n == 0 {
		out := make([]editStep, m)
		for i := 0; i < m; i++ {
			out[i] = editStep{op: opInsert, newIdx: i}
		}
		return out
	}
	if m == 0 {
		out := make([]editStep, n)
		for i := 0; i < n; i++ {
			out[i] = editStep{op: opDelete, oldIdx: i}
		}
		return out
	}

	ha := hashLines(a)
	hb := hashLines(b)
	maxD := n + m
	if maxD > maxMyersEdit {
		maxD = maxMyersEdit
	}

	offset := maxD
	v := make([]int, 2*maxD+1)
	trace := make([][]int, 0, 32)

	found := false
	for d := 0; d <= maxD; d++ {
		if d == 0 {
			trace = append(trace, nil)
		} else {
			snap := make([]int, 2*d+1)
			copy(snap, v[offset-d:offset+d+1])
			trace = append(trace, snap)
		}

		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && ha[x] == hb[y] && a[x] == b[y] {
				x++
				y++
			}
			v[offset+k] = x
			if x >= n && y >= m {
				found = true
				break
			}
		}
		if found {
			break
		}
	}

	if !found {
		// Fallback for huge/divergent files: single delete-all + insert-all block.
		out := make([]editStep, 0, n+m)
		for i := 0; i < n; i++ {
			out = append(out, editStep{op: opDelete, oldIdx: i})
		}
		for i := 0; i < m; i++ {
			out = append(out, editStep{op: opInsert, newIdx: i})
		}
		return out
	}

	// Backtrack from (n, m) to (0, 0).
	rev := make([]editStep, 0, n+m)
	x, y := n, m
	for d := len(trace) - 1; d > 0; d-- {
		prev := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && prev[d+k-1] < prev[d+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := prev[d+prevK]
		prevY := prevX - prevK

		for x > prevX && y > prevY {
			x--
			y--
			rev = append(rev, editStep{op: opEqual, oldIdx: x, newIdx: y})
		}
		if x > prevX {
			x--
			rev = append(rev, editStep{op: opDelete, oldIdx: x})
		} else if y > prevY {
			y--
			rev = append(rev, editStep{op: opInsert, newIdx: y})
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		rev = append(rev, editStep{op: opEqual, oldIdx: x, newIdx: y})
	}

	// Reverse in place.
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

func buildHunks(ops []editStep, oldLines, newLines []string, ctx int) []Hunk {
	if len(ops) == 0 {
		return nil
	}

	// Find indices of non-equal steps.
	type span struct{ start, end int }
	var spans []span
	for i, st := range ops {
		if st.op == opEqual {
			continue
		}
		s := i - ctx
		if s < 0 {
			s = 0
		}
		e := i + ctx + 1
		if e > len(ops) {
			e = len(ops)
		}
		if len(spans) > 0 && s <= spans[len(spans)-1].end {
			spans[len(spans)-1].end = e
		} else {
			spans = append(spans, span{start: s, end: e})
		}
	}
	if len(spans) == 0 {
		return nil
	}

	hunks := make([]Hunk, 0, len(spans))
	for _, sp := range spans {
		var h Hunk
		oldCount, newCount := 0, 0
		oldStart, newStart := 0, 0
		oldSet, newSet := false, false

		for i := sp.start; i < sp.end; i++ {
			st := ops[i]
			switch st.op {
			case opEqual:
				if !oldSet {
					oldStart = st.oldIdx + 1
					oldSet = true
				}
				if !newSet {
					newStart = st.newIdx + 1
					newSet = true
				}
				oldCount++
				newCount++
				h.Lines = append(h.Lines, DiffLine{
					Kind:    LineContext,
					OldLine: st.oldIdx + 1,
					NewLine: st.newIdx + 1,
					Content: oldLines[st.oldIdx],
				})
			case opDelete:
				if !oldSet {
					oldStart = st.oldIdx + 1
					oldSet = true
				}
				if !newSet {
					// Next new line position.
					newStart = nextNewLine(ops, i) + 1
					newSet = true
				}
				oldCount++
				h.Lines = append(h.Lines, DiffLine{
					Kind:    LineDeletion,
					OldLine: st.oldIdx + 1,
					Content: oldLines[st.oldIdx],
				})
			case opInsert:
				if !oldSet {
					oldStart = nextOldLine(ops, i) + 1
					oldSet = true
				}
				if !newSet {
					newStart = st.newIdx + 1
					newSet = true
				}
				newCount++
				h.Lines = append(h.Lines, DiffLine{
					Kind:    LineAddition,
					NewLine: st.newIdx + 1,
					Content: newLines[st.newIdx],
				})
			}
		}

		if oldCount == 0 {
			oldStart = 0
		}
		if newCount == 0 {
			newStart = 0
		}
		h.OldStart = oldStart
		h.OldCount = oldCount
		h.NewStart = newStart
		h.NewCount = newCount
		h.Header = fmt.Sprintf("@@ -%d,%d +%d,%d @@", oldStart, oldCount, newStart, newCount)
		hunks = append(hunks, h)
	}
	return hunks
}

func nextOldLine(ops []editStep, idx int) int {
	for i := idx - 1; i >= 0; i-- {
		if ops[i].op != opInsert {
			return ops[i].oldIdx + 1
		}
	}
	return 0
}

func nextNewLine(ops []editStep, idx int) int {
	for i := idx - 1; i >= 0; i-- {
		if ops[i].op != opDelete {
			return ops[i].newIdx + 1
		}
	}
	return 0
}

func formatUnifiedDiff(path, oldPath string, status DiffStatus, hunks []Hunk, oldLF, newLF bool, oldTotal, newTotal int) string {
	var b strings.Builder
	aPath := path
	if oldPath != "" {
		aPath = oldPath
	}
	fmt.Fprintf(&b, "diff --git a/%s b/%s\n", aPath, path)
	switch status {
	case StatusAdded:
		b.WriteString("new file mode 100644\n")
		b.WriteString("--- /dev/null\n")
		fmt.Fprintf(&b, "+++ b/%s", path)
	case StatusDeleted:
		b.WriteString("deleted file mode 100644\n")
		fmt.Fprintf(&b, "--- a/%s\n", aPath)
		b.WriteString("+++ /dev/null")
	case StatusRenamed:
		fmt.Fprintf(&b, "rename from %s\nrename to %s\n", aPath, path)
		fmt.Fprintf(&b, "--- a/%s\n+++ b/%s", aPath, path)
	default:
		fmt.Fprintf(&b, "--- a/%s\n+++ b/%s", aPath, path)
	}

	for _, h := range hunks {
		b.WriteByte('\n')
		b.WriteString(h.Header)
		for _, l := range h.Lines {
			b.WriteByte('\n')
			switch l.Kind {
			case LineContext:
				b.WriteByte(' ')
			case LineAddition:
				b.WriteByte('+')
			case LineDeletion:
				b.WriteByte('-')
			}
			b.WriteString(l.Content)

			if !oldLF && l.Kind != LineAddition && l.OldLine == oldTotal {
				b.WriteString("\n\\ No newline at end of file")
			}
			if !newLF && l.Kind != LineDeletion && l.NewLine == newTotal {
				b.WriteString("\n\\ No newline at end of file")
			}
		}
	}
	return b.String()
}
