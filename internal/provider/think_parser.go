package provider

import "strings"

// thinkTagSplitter extracts leading <think>...</think> blocks emitted inline
// inside delta.content by OpenAI-compatible servers (Ollama, vLLM, LM Studio,
// DeepSeek-R1/Qwen3 distills) that don't separate reasoning_content at the
// transport layer.
//
// It only enters thinking mode if the first non-whitespace characters of the
// assistant stream are "<think>". Normal prose mentioning "<think>" mid-reply
// is never hijacked.
type thinkTagSplitter struct {
	state int // 0=start, 1=inThink, 2=passthrough
	buf   strings.Builder
}

const (
	thinkStart       = 0
	thinkInside      = 1
	thinkPassthrough = 2
	openThinkTag     = "<think>"
	closeThinkTag    = "</think>"
)

// Feed consumes one content delta and returns (reasoningChunk, textChunk).
func (s *thinkTagSplitter) Feed(chunk string) (reasoning string, text string) {
	if chunk == "" {
		return "", ""
	}
	if s.state == thinkPassthrough {
		return "", chunk
	}
	var rOut, tOut strings.Builder
	s.buf.WriteString(chunk)

	for {
		cur := s.buf.String()
		if cur == "" {
			break
		}
		switch s.state {
		case thinkStart:
			trimmed := strings.TrimLeft(cur, " \t\r\n")
			if trimmed == "" {
				// Still only whitespace; wait to see if <think> follows.
				return rOut.String(), tOut.String()
			}
			if strings.HasPrefix(trimmed, openThinkTag) {
				rest := trimmed[len(openThinkTag):]
				// Strip a single leading newline immediately after <think>.
				if strings.HasPrefix(rest, "\r\n") {
					rest = rest[2:]
				} else if strings.HasPrefix(rest, "\n") {
					rest = rest[1:]
				}
				s.buf.Reset()
				s.buf.WriteString(rest)
				s.state = thinkInside
				continue
			}
			if strings.HasPrefix(openThinkTag, trimmed) {
				// Partial prefix of "<think>" across chunk boundary; keep buffering.
				return rOut.String(), tOut.String()
			}
			// Definitely normal prose — flush everything and stay passthrough.
			tOut.WriteString(cur)
			s.buf.Reset()
			s.state = thinkPassthrough
			return rOut.String(), tOut.String()

		case thinkInside:
			if idx := strings.Index(cur, closeThinkTag); idx >= 0 {
				rOut.WriteString(cur[:idx])
				rest := cur[idx+len(closeThinkTag):]
				// Strip immediate leading newlines between </think> and the answer.
				rest = strings.TrimLeft(rest, "\r\n")
				s.buf.Reset()
				s.state = thinkPassthrough
				if rest != "" {
					tOut.WriteString(rest)
				}
				return rOut.String(), tOut.String()
			}
			// Keep up to len(closeThinkTag)-1 trailing bytes in case "</think>"
			// is split across chunks; emit everything before that safely.
			keep := partialSuffixMatch(cur, closeThinkTag)
			emit := len(cur) - keep
			if emit > 0 {
				rOut.WriteString(cur[:emit])
				rem := cur[emit:]
				s.buf.Reset()
				s.buf.WriteString(rem)
			}
			return rOut.String(), tOut.String()
		}
	}
	return rOut.String(), tOut.String()
}

// Flush drains any buffered partial tag bytes at end-of-stream.
func (s *thinkTagSplitter) Flush() (reasoning string, text string) {
	rem := s.buf.String()
	s.buf.Reset()
	if rem == "" {
		return "", ""
	}
	if s.state == thinkInside {
		return rem, ""
	}
	return "", rem
}

// partialSuffixMatch returns the length of the longest non-empty suffix of s
// that is a strict prefix of target.
func partialSuffixMatch(s, target string) int {
	maxCheck := len(target) - 1
	if maxCheck > len(s) {
		maxCheck = len(s)
	}
	for n := maxCheck; n > 0; n-- {
		if strings.HasSuffix(s, target[:n]) {
			return n
		}
	}
	return 0
}
