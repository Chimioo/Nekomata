package agent

import (
	"context"
	"time"

	"nekomata/api"
	"nekomata/internal/domain"
	"nekomata/internal/errx"
)

// Service adapts Runtime to api.CoreService (keeps gateway decoupled from agent impl).
type Service struct{ R *Runtime }

var _ api.CoreService = (*Service)(nil)

func (s *Service) CreateThread(projectID, title string) (api.Thread, error) {
	if projectID == "" {
		return api.Thread{}, errx.InvalidConfig("project_id required")
	}
	now := time.Now().UTC().UnixMilli()
	t := domain.Thread{
		ID: string(domain.NewID()),
		ProjectID: projectID,
		Title: title,
		Profile: domain.Profile{},
		MemoryMode: "inherit",
		CreatedAt: now, UpdatedAt: now,
	}
	if err := s.R.st.CreateThread(context.Background(), t); err != nil {
		return api.Thread{}, err
	}
	return toAPIThread(t), nil
}

func (s *Service) ListThreads(projectID string) ([]api.Thread, error) {
	ths, _, err := s.R.st.ListThreads(context.Background(), projectID, 50, "")
	if err != nil {
		return nil, err
	}
	out := make([]api.Thread, 0, len(ths))
	for _, t := range ths {
		out = append(out, toAPIThread(t))
	}
	return out, nil
}

func (s *Service) ReadThread(threadID string, afterSeq int64, limit int) (api.Thread, []api.Item, error) {
	th, err := s.R.st.GetThread(context.Background(), threadID)
	if err != nil {
		return api.Thread{}, nil, err
	}
	items, err := s.R.st.ListItems(context.Background(), threadID, afterSeq, limit)
	if err != nil {
		return api.Thread{}, nil, err
	}
	out := make([]api.Item, 0, len(items))
	for _, it := range items {
		out = append(out, toAPIItem(it))
	}
	return toAPIThread(th), out, nil
}

func (s *Service) StartTurn(threadID, text, providerID, model string) (string, error) {
	return s.R.StartTurn(context.Background(), threadID, text, StartOpts{ProviderID: providerID, Model: model})
}

func (s *Service) CreateApproval(id, threadID, tool, kind string, req map[string]any) error {
	return s.R.st.CreateApproval(context.Background(), id, threadID, tool, kind, req)
}

func (s *Service) CASApproval(id, fromStatus, toStatus string, resp map[string]any) (bool, error) {
	return s.R.st.CASApproval(context.Background(), id, fromStatus, toStatus, resp)
}

func toAPIThread(t domain.Thread) api.Thread {
	return api.Thread{
		ID: t.ID, ProjectID: t.ProjectID, Title: t.Title,
		ParentThreadID: t.ParentThreadID, ForkAtSeq: t.ForkAtSeq,
		MemoryMode: t.MemoryMode, LastSeq: t.LastSeq, Archived: t.Archived,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
}

func toAPIItem(it domain.Item) api.Item {
	var mr string
	if it.ModelRole != "" {
		mr = string(it.ModelRole)
	}
	return api.Item{
		ID: it.ID, ThreadID: it.ThreadID, Seq: it.Seq, TurnID: it.TurnID,
		Kind: it.Kind, Origin: string(it.Origin), ModelRole: mr,
		Vis: it.Vis, Status: it.Status, SupersededBy: it.SupersededBy,
		AnchorSeq: it.AnchorSeq, AnchorAfter: it.AnchorAfter,
		Payload: it.Payload, ProviderData: it.ProviderData, CreatedAt: it.CreatedAt,
	}
}
