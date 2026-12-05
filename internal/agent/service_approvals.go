package agent

import (
	"context"

	"nekomata/internal/domain"
	"nekomata/internal/store"
)

func (s *Service) CreateApproval(id, threadID, tool, kind string, req map[string]any) error {
	return s.R.st.CreateApproval(context.Background(), id, threadID, tool, kind, req)
}

func (s *Service) CASApproval(id, fromStatus, toStatus string, resp map[string]any) (bool, error) {
	return s.R.st.CASApproval(context.Background(), id, fromStatus, toStatus, resp)
}

func (s *Service) GetApproval(id string) (map[string]any, error) {
	a, err := s.R.st.GetApproval(context.Background(), id)
	if err != nil {
		return nil, err
	}
	return approvalMap(a), nil
}

func (s *Service) ListApprovals(threadID, status string, limit int) ([]map[string]any, error) {
	list, err := s.R.st.ListApprovals(context.Background(), threadID, status, limit)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list))
	for _, a := range list {
		out = append(out, approvalMap(a))
	}
	return out, nil
}

func approvalMap(a store.ApprovalRow) map[string]any {
	return map[string]any{
		"approval_id": a.ID, "thread_id": a.ThreadID, "tool": a.Tool, "kind": a.Kind,
		"status": a.Status, "request": a.Request, "response": a.Response,
		"created_at": a.CreatedAt, "resolved_at": a.ResolvedAt, "winner_device": a.Winner,
	}
}

func (s *Service) CreateElicitation(threadID string, schema map[string]any, prompt string) (string, error) {
	id := string(domain.NewID())
	err := s.R.st.CreateElicitation(context.Background(), store.Elicitation{ID: id, ThreadID: threadID, Schema: schema, Prompt: prompt})
	return id, err
}

func (s *Service) CreateElicitationWithID(id, threadID string, schema map[string]any, prompt string) error {
	return s.R.st.CreateElicitation(context.Background(), store.Elicitation{
		ID: id, ThreadID: threadID, Schema: schema, Prompt: prompt,
	})
}

func (s *Service) ResolveElicitation(id string, result map[string]any) error {
	return s.R.st.ResolveElicitation(context.Background(), id, result)
}

func (s *Service) ListElicitations(threadID string) ([]map[string]any, error) {
	list, err := s.R.st.ListPendingElicitations(context.Background(), threadID)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list))
	for _, e := range list {
		out = append(out, map[string]any{
			"elicit_id": e.ID, "thread_id": e.ThreadID, "schema": e.Schema,
			"prompt": e.Prompt, "status": e.Status, "created_at": e.CreatedAt,
		})
	}
	return out, nil
}
