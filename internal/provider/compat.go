package provider

import (
	"os"
	"regexp"
	"strings"
	"time"
)

// ExpandTemplates renders {{secret.NAME}} {{env.NAME}} {{thread.id}} {{uuid}} {{now}}.
func ExpandTemplates(s string, secrets map[string]string, threadID string) string {
	re := regexp.MustCompile(`\{\{\s*(secret|env|thread|uuid|now)(?:\.([A-Za-z0-9_\-]+))?\s*\}\}`)
	return re.ReplaceAllStringFunc(s, func(m string) string {
		parts := re.FindStringSubmatch(m)
		if len(parts) < 3 {
			return m
		}
		switch parts[1] {
		case "secret":
			if v, ok := secrets[parts[2]]; ok {
				return v
			}
			return m
		case "env":
			return os.Getenv(parts[2])
		case "thread":
			if parts[2] == "id" {
				return threadID
			}
			return m
		case "uuid":
			return "00000000-0000-4000-8000-000000000000"
		case "now":
			return time.Now().UTC().Format(time.RFC3339)
		}
		return m
	})
}

// MergeBody applies RFC7396 merge patch (null deletes) then returns merged map.
func MergeBody(base map[string]any, patch map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range patch {
		if v == nil {
			delete(out, k)
			continue
		}
		if bm, ok := out[k].(map[string]any); ok {
			if pm, ok := v.(map[string]any); ok {
				out[k] = MergeBody(bm, pm)
				continue
			}
		}
		out[k] = v
	}
	return out
}

// Backoff returns exponential backoff with jitter ceiling (500ms*2^n, max 3 retries).
func Backoff(retry int) time.Duration {
	base := 500 * time.Millisecond
	for i := 0; i < retry; i++ {
		base *= 2
	}
	if base > 4*time.Second {
		base = 4 * time.Second
	}
	return base
}

var _ = strings.ToLower
