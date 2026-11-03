package api

// CoreService is the business boundary spoken over NMP.
// Defined in api so both gateway and agent depend only on api (see Plan 00 S2).
type CoreService interface {
	CreateThread(projectID, title string) (Thread, error)
	ListThreads(projectID string) ([]Thread, error)
	ReadThread(threadID string, afterSeq int64, limit int) (Thread, []Item, error)
	StartTurn(threadID, text, providerID, model string) (string, error)
	// Approvals persist the S->C request race (Plan 01 S5/S8): memory CAS stays
	// authoritative for first-responder-wins; the store mirror enables replay.
	CreateApproval(id, threadID, tool, kind string, req map[string]any) error
	CASApproval(id, fromStatus, toStatus string, resp map[string]any) (bool, error)
}
