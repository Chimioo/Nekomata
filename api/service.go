package api

import "context"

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

// AdvancedCore is the extended NMP surface (Plan 01 §4). The gateway
// type-asserts it so minimal test doubles remain valid.
type AdvancedCore interface {
	CoreService

	// thread
	ListThreadsPaged(projectID string, limit int, cursor string, archived bool) ([]Thread, string, error)
	ForkThread(threadID string, atSeq int64, title string) (Thread, error)
	UpdateThreadTitle(threadID, title string) error
	ArchiveThread(threadID string, archived int) error
	SearchThreads(query string, projectID *string, limit int) ([]SearchHit, error)

	// turn
	StartTurnFull(threadID, text string, attachments []map[string]any, overrides map[string]any, clientReqID string) (string, error)
	SteerTurn(threadID, message string) error
	InterruptTurn(threadID string) error
	// CompactThread forces an L2 compaction with operator focus (Plan 05 §5.5);
	// returns the appended compaction item.
	CompactThread(threadID, focus string) (Item, error)

	// approvals / elicitation
	GetApproval(id string) (map[string]any, error)
	ListApprovals(threadID, status string, limit int) ([]map[string]any, error)
	CreateElicitation(threadID string, schema map[string]any, prompt string) (string, error)
	CreateElicitationWithID(id, threadID string, schema map[string]any, prompt string) error
	ResolveElicitation(id string, result map[string]any) error
	ListElicitations(threadID string) ([]map[string]any, error)

	// config
	ConfigRead(scope, projectID, threadID string, keys []string) (map[string]any, int64, error)
	ConfigWrite(scope, projectID, threadID string, patch map[string]any, actorNote string) (int64, error)
	ConfigSchema() map[string]any

	// provider
	ProviderList() []ProviderInfo
	ProviderTest(providerID, model string) (map[string]any, error)
	ProviderSetSecret(name, value string) error

	// mcp / skill / hook
	MCPList() []map[string]any
	MCPRestart(server string) error
	// MCPSetEnabled flips a server live without a Core restart (disable is
	// immediate; enable connects with StartAll semantics).
	MCPSetEnabled(ctx context.Context, server string, enabled bool) error	// MCPAppCall routes one sandbox page tool call into the owning server
	// (Plan 09 §5 page → Core → MCP → page round trip).
	MCPAppCall(server, callID, tool, args string) (map[string]any, error)
	// MCPOAuthStart begins the device-code flow; MCPOAuthCallback exchanges
	// an auth code or performs one rate-limited device poll (Plan 09 §6);
	// MCPOAuthRefresh rotates via the stored refresh token (RFC 6749 §6).
	MCPOAuthStart(server string) (map[string]any, error)
	MCPOAuthCallback(server, code, state string) (map[string]any, error)
	MCPOAuthRefresh(server string) (map[string]any, error)
	// MCP resource/prompt surface (Plan 09 §4). Lists return all entries
	// (optionally filtered by server); reads render untrusted text escaped.
	MCPResourceList(server string) []map[string]any
	MCPResourceRead(server, uri string) (string, error)
	MCPPromptList(server string) []map[string]any
	MCPPromptGet(server, name, args string) (string, error)
	SkillList(scope string) []map[string]any
	SkillRead(name string) (string, error)
	HookList() []map[string]any
	HookTest(event string, payload map[string]any) (map[string]any, error)

	// memory
	MemoryList(scope, scopeID string, limit int) ([]map[string]any, error)
	MemorySearch(query, scope, scopeID string, limit int) ([]map[string]any, error)
	MemoryWrite(scope, scopeID, kind, content string) (string, error)
	MemoryUpdate(id string, patch map[string]any) error
	MemoryDelete(id string) error

	// fs / blob
	FSList(path string) ([]map[string]any, error)
	FSRead(path string, offset, limit int) (string, error)
	BlobPut(blobID string, chunkIndex int, data []byte, eof bool, mime string) (map[string]any, error)
	BlobGet(sha string, offset, length int) ([]byte, bool, int64, error)

	// device / system
	DeviceList() []map[string]any
	DeviceRevoke(deviceID string) error
	Usage(threadID string, limit int) ([]map[string]any, error)
	RequestLog(threadID string) []map[string]any

	// workspace trust (Plan 04 §5)
	TrustStatus(projectID string) (trusted bool, fingerprint string, err error)
	ApproveTrust(projectID, deviceID string) error

	// events: subscribe a gateway connection to a thread; fn is called for
	// item/*, turn/*, notification/*, approval/*, elicit/* events.
	Subscribe(connID string, fn func(threadID, method string, params map[string]any))
	Unsubscribe(connID string)
}

type SearchHit struct {
	ThreadID string `json:"thread_id"`
	Seq      int64  `json:"seq"`
	Kind     string `json:"kind"`
	Text     string `json:"text"`
}

type ProviderInfo struct {
	ID     string   `json:"id"`
	Models []string `json:"models"`
}

// UnimplementedCore returns an internal error for every method. Embed it in
// test doubles or partial services.
type UnimplementedCore struct{}

func (UnimplementedCore) CreateThread(string, string) (Thread, error) {
	return Thread{}, &UnsupportedError{"CreateThread"}
}
func (UnimplementedCore) ListThreads(string) ([]Thread, error) {
	return nil, &UnsupportedError{"ListThreads"}
}
func (UnimplementedCore) ReadThread(string, int64, int) (Thread, []Item, error) {
	return Thread{}, nil, &UnsupportedError{"ReadThread"}
}
func (UnimplementedCore) StartTurn(string, string, string, string) (string, error) {
	return "", &UnsupportedError{"StartTurn"}
}
func (UnimplementedCore) CreateApproval(string, string, string, string, map[string]any) error {
	return &UnsupportedError{"CreateApproval"}
}
func (UnimplementedCore) CASApproval(string, string, string, map[string]any) (bool, error) {
	return false, &UnsupportedError{"CASApproval"}
}

// UnsupportedError marks an optional capability absent in a test double.
type UnsupportedError struct{ Method string }

func (e *UnsupportedError) Error() string { return "unsupported: " + e.Method }
