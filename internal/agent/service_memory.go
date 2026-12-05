package agent

import (
	"context"

	"nekomata/internal/errx"
	"nekomata/internal/memory"
)

func (s *Service) MemoryList(scope, scopeID string, limit int) ([]map[string]any, error) {
	if s.Memory == nil {
		return nil, errx.InvalidConfig("memory unavailable")
	}
	list, err := s.Memory.List(context.Background(), memory.Scope(scope), scopeID, limit)
	if err != nil {
		return nil, err
	}
	return memoryMaps(list), nil
}

func (s *Service) MemorySearch(query, scope, scopeID string, limit int) ([]map[string]any, error) {
	if s.Memory == nil {
		return nil, errx.InvalidConfig("memory unavailable")
	}
	list, err := s.Memory.SearchContext(context.Background(), memory.Scope(scope), scopeID, query, limit)
	if err != nil {
		return nil, err
	}
	return memoryMaps(list), nil
}

func (s *Service) MemoryWrite(scope, scopeID, kind, content string) (string, error) {
	if s.Memory == nil {
		return "", errx.InvalidConfig("memory unavailable")
	}
	e, err := s.Memory.WriteContext(context.Background(), memory.Scope(scope), scopeID, kind, content)
	if err != nil {
		return "", err
	}
	return e.ID, nil
}

func (s *Service) MemoryUpdate(id string, patch map[string]any) error {
	if s.Memory == nil {
		return errx.InvalidConfig("memory unavailable")
	}
	return s.Memory.Update(context.Background(), id, func(e *memory.Entry) {
		if v, ok := patch["content"].(string); ok {
			e.Content = v
		}
		if v, ok := patch["kind"].(string); ok {
			e.Kind = v
		}
		if v, ok := patch["status"].(string); ok {
			e.Status = v
		}
		if v, ok := patch["pinned"].(bool); ok {
			e.Pinned = v
		}
		if v, ok := patch["scope"].(string); ok {
			e.Scope = memory.Scope(v)
		}
	})
}

func (s *Service) MemoryDelete(id string) error {
	if s.Memory == nil {
		return errx.InvalidConfig("memory unavailable")
	}
	return s.Memory.Delete(context.Background(), id)
}

func memoryMaps(list []memory.Entry) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, e := range list {
		out = append(out, map[string]any{
			"id": e.ID, "scope": string(e.Scope), "scope_id": e.ScopeID, "kind": e.Kind,
			"content": e.Content, "tags": e.Tags, "status": e.Status, "pinned": e.Pinned,
			"created_at": e.CreatedAt, "updated_at": e.UpdatedAt, "use_count": e.UseCount,
		})
	}
	return out
}
