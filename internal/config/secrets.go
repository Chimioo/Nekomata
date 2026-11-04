package config

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// tmplRe matches the frozen template variable set from Plan 04 §4:
// {{secret.NAME}} {{env.NAME}} {{thread.id}} {{uuid}} {{now}}.
var tmplRe = regexp.MustCompile(`\{\{\s*(secret|env|thread\.id|uuid|now)\.?\s*([A-Za-z0-9_\-]*)\s*\}\}`)

// SecretStore resolves secret:// values. Precedence: in-memory (UI push) >
// environment > explicit directory > $NEKOMATA_HOME secrets dir > ~/.nekomata/secrets.
type SecretStore struct {
	Mem map[string]string
	Dir string
}

// Get looks up a secret by name. Plaintext values are never returned in
// config/read; this is only used to render outbound requests (Plan 04 §4).
func (s *SecretStore) Get(name string) (string, bool) {
	if name == "" {
		return "", false
	}
	if s != nil && s.Mem != nil {
		if v, ok := s.Mem[name]; ok {
			return v, true
		}
	}
	if v, ok := os.LookupEnv("NEKOMATA_SECRET_" + name); ok {
		return v, true
	}
	if s != nil && s.Dir != "" {
		if b, err := os.ReadFile(filepath.Join(s.Dir, name)); err == nil {
			return strings.TrimSpace(string(b)), true
		}
	}
	if home := NekomataHome(); home != "" {
		if b, err := os.ReadFile(filepath.Join(home, "secrets", name)); err == nil {
			return strings.TrimSpace(string(b)), true
		}
	}
	return "", false
}

// NekomataHome returns $NEKOMATA_HOME or ~/.nekomata.
func NekomataHome() string {
	if v := os.Getenv("NEKOMATA_HOME"); v != "" {
		return v
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".nekomata")
	}
	return ""
}

// ExpandTemplate renders template variables in a single string. Unknown
// variables are left verbatim (fail-open for display; provider validation
// rejects unknown variables).
func ExpandTemplate(s string, store *SecretStore, threadID string) string {
	return tmplRe.ReplaceAllStringFunc(s, func(m string) string {
		parts := tmplRe.FindStringSubmatch(m)
		if len(parts) != 3 {
			return m
		}
		switch parts[1] {
		case "secret":
			if v, ok := store.Get(parts[2]); ok {
				return v
			}
			return m
		case "env":
			if v, ok := os.LookupEnv(parts[2]); ok {
				return v
			}
			return m
		case "thread.id":
			if threadID == "" {
				return m
			}
			return threadID
		case "uuid":
			return newUUID()
		case "now":
			return time.Now().UTC().Format(time.RFC3339)
		}
		return m
	})
}

// ExpandMap renders templates in header/query maps. Values only; keys are
// left untouched.
func ExpandMap(in map[string]string, store *SecretStore, threadID string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = ExpandTemplate(v, store, threadID)
	}
	return out
}

// ExpandSecretRef resolves a secret://name reference; other forms pass through.
func ExpandSecretRef(ref string, store *SecretStore) (string, bool) {
	if !IsSecretRef(ref) {
		return ref, ref != ""
	}
	return store.Get(SecretName(ref))
}

func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "00000000-0000-4000-8000-000000000000"
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}
