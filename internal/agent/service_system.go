package agent

import (
	"context"
)

func (s *Service) DeviceList() []map[string]any {
	list, err := s.R.st.ListDevices(context.Background())
	if err != nil {
		return nil
	}
	out := make([]map[string]any, 0, len(list))
	for _, d := range list {
		out = append(out, map[string]any{
			"id": d.ID, "name": d.Name, "scopes": d.Scopes,
			"created_at": d.CreatedAt, "last_seen": d.LastSeen, "revoked": d.Revoked,
		})
	}
	return out
}

func (s *Service) DeviceRevoke(deviceID string) error {
	return s.R.st.RevokeDevice(context.Background(), deviceID)
}

func (s *Service) Usage(threadID string, limit int) ([]map[string]any, error) {
	list, err := s.R.st.ListUsage(context.Background(), threadID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list))
	for _, u := range list {
		unpriced := true
		if s.R != nil {
			unpriced = !s.R.Pricer.Priced(u.Model, u.Provider)
		}
		out = append(out, map[string]any{
			"id": u.ID, "thread_id": u.ThreadID, "turn_id": u.TurnID, "provider": u.Provider,
			"model": u.Model, "in_tok": u.InTok, "out_tok": u.OutTok,
			"cache_read": u.CacheRead, "cache_write": u.CacheWrite, "reasoning_tok": u.ReasoningTok,
			"cost_micro": u.CostMicro, "unpriced": unpriced,
			"latency_ms": u.LatencyMs, "created_at": u.CreatedAt,
		})
	}
	return out, nil
}

// ---- helpers ----

// RequestLog returns redacted provider snapshots (request inspector).
func (s *Service) RequestLog(threadID string) []map[string]any {
	if s.R == nil || s.R.Inspector == nil {
		return nil
	}
	list := s.R.Inspector.List(threadID)
	out := make([]map[string]any, 0, len(list))
	for _, x := range list {
		out = append(out, map[string]any{
			"thread_id": x.ThreadID, "turn_id": x.TurnID, "provider": x.Provider,
			"model": x.Model, "req_hash": x.ReqHash, "redacted_req": x.RedactedReq,
			"resp_head": x.RespHead, "usage": x.Usage, "latency_ms": x.LatencyMs, "at": x.At,
		})
	}
	return out
}
