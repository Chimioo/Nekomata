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

// ThreadAPI is the extended thread surface (Plan 01 §4).
type ThreadAPI interface {
	ListThreadsPaged(projectID string, limit int, cursor string, archived bool) ([]Thread, string, error)
	ForkThread(threadID string, atSeq int64, title string) (Thread, error)
	UpdateThreadTitle(threadID, title string) error
	// GenerateThreadTitle derives a concise title from the conversation via
	// the active model and returns the updated thread. force=false only fills
	// placeholder titles; force=true regenerates on demand.
	GenerateThreadTitle(threadID string, force bool) (Thread, error)
	ArchiveThread(threadID string, archived int) error
	SearchThreads(query string, projectID *string, limit int) ([]SearchHit, error)
}

// TurnAPI is the extended turn surface.
type TurnAPI interface {
	StartTurnFull(threadID, text string, attachments []map[string]any, overrides map[string]any, clientReqID string) (string, error)
	SteerTurn(threadID, message string) error
	InterruptTurn(threadID string) error
	// CompactThread forces an L2 compaction with operator focus (Plan 05 §5.5);
	// returns the appended compaction item.
	CompactThread(threadID, focus string) (Item, error)
}

// ApprovalAPI is the approvals/elicitation surface. CreateApproval and
// CASApproval remain on CoreService for the minimal gateway path.
type ApprovalAPI interface {
	GetApproval(id string) (map[string]any, error)
	ListApprovals(threadID, status string, limit int) ([]map[string]any, error)
	CreateElicitation(threadID string, schema map[string]any, prompt string) (string, error)
	CreateElicitationWithID(id, threadID string, schema map[string]any, prompt string) error
	ResolveElicitation(id string, result map[string]any) error
	ListElicitations(threadID string) ([]map[string]any, error)
}

// ConfigAPI is the four-layer configuration surface.
type ConfigAPI interface {
	ConfigRead(scope, projectID, threadID string, keys []string) (map[string]any, int64, error)
	ConfigWrite(scope, projectID, threadID string, patch map[string]any, actorNote string) (int64, error)
	ConfigSchema() map[string]any
}

// ProviderAPI is the provider registry surface.
type ProviderAPI interface {
	ProviderList() []ProviderInfo
	ProviderTest(providerID, model string) (map[string]any, error)
	ProviderSetSecret(name, value string, persist bool) error
	// ProviderSave replaces one provider table (global scope) and hot-reloads
	// the hub; cfgMap uses snake_case TOML keys. ProviderDelete removes one
	// provider. ProviderFetchModels lists upstream model ids for
	// OpenAI-compatible endpoints.
	ProviderSave(providerID string, cfgMap map[string]any) (int64, error)
	ProviderDelete(providerID string) (int64, error)
	ProviderFetchModels(providerID, baseURL, apiKey, apiType string) (map[string]any, error)
}

// MCPAPI is the MCP lifecycle, tool, resource, prompt, app and OAuth surface.
type MCPAPI interface {
	MCPList() []map[string]any
	MCPToolList(server string) []map[string]any
	MCPRestart(server string) error
	MCPTest(ctx context.Context, server string) (map[string]any, error)
	// MCPSetEnabled flips a server live without a Core restart (disable is
	// immediate; enable connects with StartAll semantics).
	MCPSetEnabled(ctx context.Context, server string, enabled bool) error
	MCPSave(ctx context.Context, server string, cfgMap map[string]any) (int64, error)
	MCPDelete(server string) (int64, error)
	// MCPAppCall routes one sandbox page tool call into the owning server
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
	// MCPCall invokes one namespaced tool (wire "server/tool").
	MCPCall(server, tool, args string) (string, error)
}

// SkillHookAPI is the skill/hook discovery, management, and hook dry-run surface.
type SkillHookAPI interface {
	SkillList(scope string) []map[string]any
	SkillRead(name string) (string, error)
	SkillSave(name, scope string, cfgMap map[string]any) error
	SkillDelete(name, scope string) error
	SkillSetEnabled(name string, enabled bool) (int64, error)
	SkillReload() ([]map[string]any, error)
	HookList() []map[string]any
	HookTest(event string, payload map[string]any) (map[string]any, error)
}

// MemoryAPI is the three-scope memory surface.
type MemoryAPI interface {
	MemoryList(scope, scopeID string, limit int) ([]map[string]any, error)
	MemorySearch(query, scope, scopeID string, limit int) ([]map[string]any, error)
	MemoryWrite(scope, scopeID, kind, content string) (string, error)
	MemoryUpdate(id string, patch map[string]any) error
	MemoryDelete(id string) error
}

// FileAPI is the workspace-aware fs/blob surface (empty workspaceID ==
// default; thread moves rebind future relative paths via the new workspace).
type FileAPI interface {
	FSList(workspaceID, path string) ([]map[string]any, error)
	FSRead(workspaceID, path string, offset, limit int) (string, error)
	// FSWrite creates/overwrites path (workspace-guarded, atomic).
	FSWrite(workspaceID, path, content string) (int64, error)
	BlobPut(blobID string, chunkIndex int, data []byte, eof bool, mime string) (map[string]any, error)
	BlobGet(sha string, offset, length int) ([]byte, bool, int64, error)
}

// WorkspaceAPI is the opencode worktree analogue: an isolated directory per
// task, with thread/move rebinding at the next safe boundary.
type WorkspaceAPI interface {
	WorkspaceList() ([]map[string]any, error)
	WorkspaceCreate(name, branch, base string) (map[string]any, error)
	// WorkspaceAdd registers an existing directory (nothing is created or
	// deleted on disk; removal only unregisters the record).
	WorkspaceAdd(name, path string) (map[string]any, error)
	WorkspaceRemove(id string, force bool) error
	WorkspaceDiff(workspaceID string) (map[string]any, error)
	WorkspaceThreadDiff(workspaceID, threadID string) (map[string]any, error)
	WorkspaceSnapshots(workspaceID, threadID string, limit int) ([]map[string]any, error)
	WorkspaceSnapshotCreate(workspaceID, label, threadID string) (map[string]any, error)
	WorkspaceCompare(workspaceID, fromID, toID string, paths []string) (map[string]any, error)
	WorkspaceRollback(workspaceID, snapshotID string, paths []string) (map[string]any, error)
	WorkspaceBaselineReset(workspaceID string) (map[string]any, error)
	ThreadMove(threadID, workspaceID string) (Thread, error)
}

// SystemAPI is device/system/usage and workspace-trust surface.
type SystemAPI interface {
	DeviceList() []map[string]any
	DeviceRevoke(deviceID string) error
	Usage(threadID string, limit int) ([]map[string]any, error)
	RequestLog(threadID string) []map[string]any
	// workspace trust (Plan 04 §5)
	TrustStatus(projectID string) (trusted bool, fingerprint string, err error)
	ApproveTrust(projectID, deviceID string) error
}

// EventAPI pipes Core events to gateway connections.
type EventAPI interface {
	// Subscribe a gateway connection to a thread; fn is called for item/*,
	// turn/*, notification/*, approval/*, elicit/* events.
	Subscribe(connID string, fn func(threadID, method string, params map[string]any))
	Unsubscribe(connID string)
}

// AdvancedCore is the extended NMP surface (Plan 01 §4), composed from
// capability groups so callers can depend on the smallest slice they need.
// The gateway type-asserts it so minimal test doubles remain valid.
type AdvancedCore interface {
	CoreService
	ThreadAPI
	TurnAPI
	ApprovalAPI
	ConfigAPI
	ProviderAPI
	MCPAPI
	SkillHookAPI
	MemoryAPI
	FileAPI
	WorkspaceAPI
	SystemAPI
	EventAPI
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
