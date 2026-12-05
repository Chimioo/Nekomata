package agent

import (
	"context"
	"encoding/json"

	"nekomata/internal/config"
	"nekomata/internal/domain"
	"nekomata/internal/errx"
)

func (s *Service) ConfigRead(scope, projectID, threadID string, keys []string) (map[string]any, int64, error) {
	if s.Cfg == nil {
		return nil, 0, errx.InvalidConfig("config service unavailable")
	}
	cfg := s.Cfg.Read()
	if threadID != "" {
		if th, err := s.R.st.GetThread(context.Background(), threadID); err == nil {
			if merged, err := config.ApplyOverrides(cfg, th.Overrides); err == nil {
				cfg = merged
			}
		}
	}
	b, _ := json.Marshal(cfg)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if len(keys) > 0 {
		filtered := map[string]any{}
		for _, k := range keys {
			if v, ok := m[k]; ok {
				filtered[k] = v
			}
		}
		m = filtered
	}
	return m, s.Cfg.Version(), nil
}

func (s *Service) ConfigWrite(scope, projectID, threadID string, patch map[string]any, actorNote string) (int64, error) {
	if s.Cfg == nil {
		return 0, errx.InvalidConfig("config service unavailable")
	}
	switch scope {
	case "thread":
		if threadID == "" {
			return 0, errx.InvalidConfig("thread_id required")
		}
		err := s.R.st.UpdateThread(context.Background(), threadID, func(t *domain.Thread) error {
			if t.Overrides == nil {
				t.Overrides = map[string]any{}
			}
			t.Overrides = mergeAnyMaps(t.Overrides, patch)
			return nil
		})
		return s.Cfg.Version(), err
	case "global", "project":
		path := s.Cfg.GlobalPath()
		if scope == "project" {
			path = s.Cfg.ProjectPath()
			if path == "" {
				return 0, errx.InvalidConfig("project config path unavailable")
			}
		}
		if err := config.WritePatch(path, patch); err != nil {
			return 0, err
		}
		if err := s.Cfg.Reload(); err != nil {
			return 0, err
		}
		if _, ok := patch["providers"]; ok {
			_ = s.SyncProviders()
		}
		if _, ok := patch["skills"]; ok {
			_, _ = s.SkillReload()
		}
		if _, ok := patch["mcp"]; ok {
			_ = s.SyncMCP(context.Background())
		}
		return s.Cfg.Version(), nil
	default:
		return 0, errx.InvalidConfig("scope must be global|project|thread")
	}
}

func (s *Service) ConfigSchema() map[string]any { return config.Schema() }

func mergeAnyMaps(a, b map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		if am, ok := out[k].(map[string]any); ok {
			if bm, ok2 := v.(map[string]any); ok2 {
				out[k] = mergeAnyMaps(am, bm)
				continue
			}
		}
		out[k] = v
	}
	return out
}
