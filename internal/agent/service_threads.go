package agent

import (
	"context"
	"encoding/json"
	"time"

	"nekomata/api"
	"nekomata/internal/domain"
	"nekomata/internal/errx"
)

func (s *Service) CreateThread(projectID, title string) (api.Thread, error) {
	if projectID == "" {
		projectID = "default"
	}
	if s.WsManager != nil {
		if _, err := s.WsManager.Get(projectID); err != nil {
			return api.Thread{}, errx.NotFound("workspace not found: " + projectID)
		}
		// Ensure the project row exists for the workspace (store is keyed by id).
		_ = s.R.st.CreateProject(context.Background(), projectID, projectID, s.WsManager.PathForOrDefault(projectID))
	}
	if title == "" {
		title = "untitled"
	}
	now := time.Now().UTC().UnixMilli()
	t := domain.Thread{
		ID: string(domain.NewID()), ProjectID: projectID, Title: title,
		Profile: domain.Profile{}, MemoryMode: "inherit", CreatedAt: now, UpdatedAt: now,
	}
	if err := s.R.st.CreateThread(context.Background(), t); err != nil {
		return api.Thread{}, err
	}
	s.captureSessionStartSnapshot(context.Background(), projectID, t.ID)
	return toAPIThread(t), nil
}

func (s *Service) ListThreads(projectID string) ([]api.Thread, error) {
	ths, _, err := s.R.st.ListThreads(context.Background(), projectID, 100, "")
	if err != nil {
		return nil, err
	}
	out := make([]api.Thread, 0, len(ths))
	for _, t := range ths {
		out = append(out, toAPIThread(t))
	}
	return out, nil
}

func (s *Service) ListThreadsPaged(projectID string, limit int, cursor string, archived bool) ([]api.Thread, string, error) {
	ths, next, err := s.R.st.ListThreads(context.Background(), projectID, limit, cursor)
	if err != nil {
		return nil, "", err
	}
	out := make([]api.Thread, 0, len(ths))
	for _, t := range ths {
		if archived && t.Archived == 0 {
			continue
		}
		if !archived && t.Archived != 0 {
			continue
		}
		out = append(out, toAPIThread(t))
	}
	return out, next, nil
}

// ---- workspace (opencode worktree analogue) ----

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
	if providerID == "" {
		providerID, model = s.defaultProvider()
	}
	return s.R.StartTurn(context.Background(), threadID, text, StartOpts{ProviderID: providerID, Model: model})
}

func (s *Service) StartTurnFull(threadID, text string, attachments []map[string]any, overrides map[string]any, clientReqID string) (string, error) {
	if clientReqID != "" {
		s.mu.Lock()
		if s.reqIDs == nil {
			s.reqIDs = map[string]reqIDRec{}
		}
		key := threadID + "\x00" + clientReqID
		if rec, ok := s.reqIDs[key]; ok && time.Now().UnixMilli()-rec.at < 24*3600*1000 {
			s.mu.Unlock()
			return rec.turnID, nil
		}
		s.mu.Unlock()
	}
	providerID, model := s.defaultProvider()
	reasoningEffort := ""
	if overrides != nil {
		if v, ok := overrides["provider_id"].(string); ok && v != "" {
			providerID = v
			model = ""
		} else if v, ok := overrides["provider"].(string); ok && v != "" {
			providerID = v
			model = ""
		}
		if v, ok := overrides["model"].(string); ok && v != "" {
			model = v
		}
		if v, ok := overrides["reasoning_effort"].(string); ok && v != "" {
			reasoningEffort = v
		}
	}
	turnID := string(domain.NewID())
	if clientReqID != "" {
		s.mu.Lock()
		s.reqIDs[threadID+"\x00"+clientReqID] = reqIDRec{turnID: turnID, at: time.Now().UnixMilli()}
		s.mu.Unlock()
	}
	// NMP turn/start returns immediately; the actor streams delta events.
	go func() {
		_, _ = s.R.StartTurn(context.Background(), threadID, text, StartOpts{
			ProviderID: providerID, Model: model, ReasoningEffort: reasoningEffort,
			Attachments: attachments, Overrides: overrides, ClientReqID: clientReqID, TurnID: turnID,
		})
	}()
	return turnID, nil
}

func (s *Service) SteerTurn(threadID, message string) error {
	return s.R.Steer(context.Background(), threadID, message)
}

func (s *Service) InterruptTurn(threadID string) error {
	return s.R.Interrupt(context.Background(), threadID)
}

// CompactThread forces an L2 compaction with operator focus (manual
// /compact; Plan 05 §5.5 + /compact). The compaction item is broadcast so
// attached UIs can collapse history without waiting for the next read.
func (s *Service) CompactThread(threadID, focus string) (api.Item, error) {
	it, err := s.R.CompactNow(threadID, focus)
	if err != nil {
		return api.Item{}, err
	}
	saved := toAPIItem(it)
	s.Broadcast(threadID, "item/completed", map[string]any{"thread": threadID, "item": saved})
	return saved, nil
}

// GenerateThreadTitle asks the active model for a concise title from the
// thread's first user message plus the latest assistant reply. force=false
// only fills placeholder titles ("New thread"/"untitled"); force=true
// regenerates on demand. The updated thread is broadcast as thread/updated.
func (s *Service) GenerateThreadTitle(threadID string, force bool) (api.Thread, error) {
	if threadID == "" {
		return api.Thread{}, errx.InvalidConfig("thread_id is required")
	}
	providerID, model := s.defaultProvider()
	if _, err := s.R.GenerateTitle(context.Background(), threadID, providerID, model, force); err != nil {
		return api.Thread{}, err
	}
	th, err := s.R.st.GetThread(context.Background(), threadID)
	if err != nil {
		return api.Thread{}, err
	}
	return toAPIThread(th), nil
}

func (s *Service) UpdateThreadTitle(threadID, title string) error {
	if err := s.R.st.UpdateThread(context.Background(), threadID, func(t *domain.Thread) error {
		t.Title = title
		return nil
	}); err != nil {
		return err
	}
	if th, err := s.R.st.GetThread(context.Background(), threadID); err == nil {
		out := toAPIThread(th)
		s.Broadcast(threadID, "thread/updated", map[string]any{"thread": out, "title": out.Title})
	}
	return nil
}

func (s *Service) ArchiveThread(threadID string, archived int) error {
	return s.R.st.UpdateThread(context.Background(), threadID, func(t *domain.Thread) error {
		if archived < 0 || archived > 2 {
			return errx.InvalidConfig("archived must be 0..2")
		}
		t.Archived = archived
		return nil
	})
}

func (s *Service) ForkThread(threadID string, atSeq int64, title string) (api.Thread, error) {
	ctx := context.Background()
	src, err := s.R.st.GetThread(ctx, threadID)
	if err != nil {
		return api.Thread{}, err
	}
	items, err := s.R.st.ListItems(ctx, threadID, 0, 4000)
	if err != nil {
		return api.Thread{}, err
	}
	now := time.Now().UTC().UnixMilli()
	if title == "" {
		title = src.Title + " (fork)"
	}
	nt := domain.Thread{
		ID: string(domain.NewID()), ProjectID: src.ProjectID, Title: title,
		ParentThreadID: &src.ID, ForkAtSeq: &atSeq, Profile: src.Profile,
		Overrides: src.Overrides, MemoryMode: src.MemoryMode, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.R.st.CreateThread(ctx, nt); err != nil {
		return api.Thread{}, err
	}
	var copies []domain.Item
	maxSeq := atSeq
	for _, it := range items {
		if it.Seq > atSeq {
			break
		}
		cp := it
		cp.ID = string(domain.NewID())
		cp.ThreadID = nt.ID
		cp.TurnID = nil
		cp.Seq = 0
		cp.SupersededBy = nil
		cp.Payload = deepCopyMap(it.Payload)
		cp.ProviderData = deepCopyMap(it.ProviderData)
		copies = append(copies, cp)
		if it.Seq > maxSeq {
			maxSeq = it.Seq
		}
	}
	if len(copies) > 0 {
		if _, err := s.R.st.AppendItems(ctx, copies); err != nil {
			return api.Thread{}, err
		}
	}
	marker := domain.Item{
		ID: string(domain.NewID()), ThreadID: nt.ID,
		Kind: domain.KindBranchMarker, Origin: domain.OriginSystem, ModelRole: domain.RoleNone,
		Vis: int(domain.VisUI), Status: "completed",
		Payload:   map[string]any{"fromThread": src.ID, "atSeq": atSeq},
		CreatedAt: now,
	}
	_, _ = s.R.st.AppendItem(ctx, marker)
	// Anchor the fork so its Review diff starts clean and tracks only edits
	// made after the fork (conversation-scoped diff).
	s.ensureSessionStartSnapshot(ctx, src.ProjectID, nt.ID)
	th, err := s.R.st.GetThread(ctx, nt.ID)
	if err != nil {
		return api.Thread{}, err
	}
	return toAPIThread(th), nil
}

func (s *Service) SearchThreads(query string, projectID *string, limit int) ([]api.SearchHit, error) {
	hits, err := s.R.st.SearchItems(context.Background(), query, projectID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]api.SearchHit, 0, len(hits))
	for _, h := range hits {
		out = append(out, api.SearchHit{ThreadID: h.ThreadID, Seq: h.Seq, Kind: h.Kind, Text: h.Text})
	}
	return out, nil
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

func deepCopyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}
