package gateway

import (
	"fmt"

	"nekomata/api"
)

type stubCore struct{ items int }

func (s stubCore) CreateThread(projectID, title string) (api.Thread, error) {
	return api.Thread{ID: "th", ProjectID: projectID, Title: title}, nil
}

func (s stubCore) ListThreads(projectID string) ([]api.Thread, error) {
	return []api.Thread{{ID: "th", ProjectID: projectID}}, nil
}

func (s stubCore) ReadThread(threadID string, afterSeq int64, limit int) (api.Thread, []api.Item, error) {
	var items []api.Item
	for i := int64(0); i < int64(s.items); i++ {
		seq := i + 1
		if seq <= afterSeq {
			continue
		}
		if len(items) >= limit {
			break
		}
		items = append(items, api.Item{ID: fmt.Sprintf("it-%d", seq), ThreadID: threadID, Seq: seq})
	}
	return api.Thread{ID: threadID, LastSeq: int64(s.items)}, items, nil
}

func (s stubCore) StartTurn(threadID, text, providerID, model string) (string, error) {
	return "turn-1", nil
}

func (s stubCore) CreateApproval(id, threadID, tool, kind string, req map[string]any) error {
	return nil
}

func (s stubCore) CASApproval(id, fromStatus, toStatus string, resp map[string]any) (bool, error) {
	return true, nil
}
