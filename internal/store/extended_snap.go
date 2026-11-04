//go:build nosqlite

package store

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
)

func (s *memoryStore) Snapshot(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.snapDir == "" {
		return nil
	}
	if err := os.MkdirAll(s.snapDir, 0700); err != nil {
		return err
	}
	snap := map[string]any{
		"projects": s.projects,
		"threads":  derefThreads(s.threads),
		"items":    s.items,
		"turns":    s.turns,
		"at":       nowMs(),
	}
	b, _ := json.Marshal(snap)
	tmp := filepath.Join(s.snapDir, "snapshot.json.tmp")
	dst := filepath.Join(s.snapDir, "snapshot.json")
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func derefThreads(m map[string]*threadRec) map[string]Thread {
	out := map[string]Thread{}
	for k, v := range m {
		out[k] = v.Thread
	}
	return out
}

func (s *memoryStore) Restore() error {
	if s.snapDir == "" {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(s.snapDir, "snapshot.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil
	}
	if v, ok := raw["projects"]; ok {
		_ = json.Unmarshal(v, &s.projects)
	}
	if v, ok := raw["threads"]; ok {
		var ths map[string]Thread
		if json.Unmarshal(v, &ths) == nil {
			for k, t := range ths {
				cp := t
				s.threads[k] = &threadRec{Thread: cp}
			}
		}
	}
	if v, ok := raw["items"]; ok {
		_ = json.Unmarshal(v, &s.items)
	}
	return nil
}
