package api

// NMP wire types. JSON-RPC 2.0 strict subset. All wire fields are snake_case.
// This package has zero internal dependencies by design (see Plan 00 S2).

const Protocol = "nmp/1.0"

// BinVersion is the single source of truth for the Core/CLI binary version
// (Android preflight aligns the app versionName against it before M5 ship).
const BinVersion = "0.3.0"

// JSON-RPC envelope.
type Request struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      string         `json:"id,omitempty"`
	Method  string         `json:"method,omitempty"`
	Params  map[string]any `json:"params,omitempty"`
}

type Response struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      string    `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *RPCError `json:"error,omitempty"`
}

type RPCError struct {
	Code    int        `json:"code"`
	Message string     `json:"message"`
	Data    *ErrorData `json:"data,omitempty"`
}

type ErrorData struct {
	Kind         string         `json:"kind"`
	Retryable    bool           `json:"retryable"`
	Details      map[string]any `json:"details,omitempty"`
	RetryAfterMs *int64         `json:"retry_after_ms,omitempty"`
}

// Notification is a server-to-client event (no id).
type Notification struct {
	JSONRPC string         `json:"jsonrpc"`
	Method  string         `json:"method"`
	Params  map[string]any `json:"params,omitempty"`
}

// RpcID is an opaque client-generated string, never a ULID domain ID.
type RpcID = string

// ---- initialize ----

type InitializeParams struct {
	Protocol     string       `json:"protocol"`
	Client       ClientInfo   `json:"client"`
	Capabilities Capabilities `json:"capabilities"`
}

type ClientInfo struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Platform string `json:"platform"`
}

type Capabilities struct {
	MCPApps       bool `json:"mcpApps,omitempty"`
	MCPAppsAlt    bool `json:"mcp_apps,omitempty"`
	Images        bool `json:"images,omitempty"`
	Notifications bool `json:"notifications,omitempty"`
}

type InitializeResult struct {
	Protocol     string     `json:"protocol"`
	Server       ServerInfo `json:"server"`
	Capabilities SrvCaps    `json:"capabilities"`
	Limits       Limits     `json:"limits"`
}

type ServerInfo struct {
	Version  string `json:"version"`
	Platform string `json:"platform"`
}

type SrvCaps struct {
	Sandbox   string   `json:"sandbox"`
	Executors []string `json:"executors"`
	Features  []string `json:"features"`
}

type Limits struct {
	MaxFrameBytes     int `json:"max_frame_bytes"`
	MaxParamsBytes    int `json:"max_params_bytes"`
	MaxBlobChunkBytes int `json:"max_blob_chunk_bytes"`
	HeartbeatMs       int `json:"heartbeat_ms"`
	HeartbeatMiss     int `json:"heartbeat_miss"`
}

func DefaultLimits() Limits {
	return Limits{
		MaxFrameBytes:     16777216,
		MaxParamsBytes:    4194304,
		MaxBlobChunkBytes: 1048576,
		HeartbeatMs:       15000,
		HeartbeatMiss:     3,
	}
}

// ---- thread ----

type Thread struct {
	ID             string         `json:"id"`
	ProjectID      string         `json:"project_id"`
	Title          string         `json:"title"`
	ParentThreadID *string        `json:"parent_thread_id,omitempty"`
	ForkAtSeq      *int64         `json:"fork_at_seq,omitempty"`
	Profile        map[string]any `json:"profile,omitempty"`
	Overrides      map[string]any `json:"overrides,omitempty"`
	MemoryMode     string         `json:"memory_mode,omitempty"`
	LastSeq        int64          `json:"last_seq"`
	Archived       int            `json:"archived"`
	CreatedAt      int64          `json:"created_at"`
	UpdatedAt      int64          `json:"updated_at"`
}

type Item struct {
	ID           string         `json:"id"`
	ThreadID     string         `json:"thread_id"`
	Seq          int64          `json:"seq"`
	TurnID       *string        `json:"turn_id,omitempty"`
	Kind         string         `json:"kind"`
	Origin       string         `json:"origin"`
	ModelRole    string         `json:"model_role"`
	Vis          int            `json:"vis"`
	Status       string         `json:"status"`
	SupersededBy *string        `json:"superseded_by,omitempty"`
	AnchorSeq    *int64         `json:"anchor_seq,omitempty"`
	AnchorAfter  bool           `json:"anchor_after,omitempty"`
	Payload      map[string]any `json:"payload"`
	ProviderData map[string]any `json:"provider_data,omitempty"`
	CreatedAt    int64          `json:"created_at"`
}

type AttachParams struct {
	ThreadID string `json:"thread_id"`
	AfterSeq int64  `json:"after_seq"`
}

type AttachResult struct {
	Thread   Thread `json:"thread"`
	LastSeq  int64  `json:"last_seq"`
	Replayed int    `json:"replayed"`
	HasMore  bool   `json:"has_more,omitempty"`
	CaughtUp bool   `json:"caught_up,omitempty"`
}

// Method whitelist (frozen, see 01 S2.2).
var MethodWhitelist = []string{
	"initialize",
	"authenticate/challenge",
	"authenticate",
	"thread/create",
	"thread/list",
	"thread/read",
	"thread/attach",
	"thread/fork",
	"thread/updated",
	"turn/start",
	"turn/interrupt",
	"turn/steer",
	"turn/compact",
	"approval/respond",
	"elicit/respond",
	"config/read",
	"config/write",
	"config/schema",
	"provider/list",
	"provider/test",
	"provider/setSecret",
	"mcp/list",
	"mcp/call",
	"mcp/setEnabled",
	"mcp/app_call",
	"mcp/oauth_start",
	"mcp/oauth_refresh",
	"mcp/oauthCallback",
	"mcp/resource_list",
	"mcp/resource_read",
	"mcp/prompt_list",
	"mcp/prompt_get",
	"skill/list",
	"hook/list",
	"memory/search",
	"memory/write",
	"fs/read",
	"fs/write",
	"blob/put",
	"blob/get",
	"device/pair",
	"device/confirm",
	"system/info",
	"system/config",
	"executor/run",
}

// Event whitelist (S->C).
var EventWhitelist = []string{
	"item/delta",
	"item/snapshot",
	"item/completed",
	"turn/started",
	"turn/completed",
	"turn/failed",
	"approval/request",
	"elicit/request",
	"approval/resolved",
	"thread/updated",
	"mcp/status",
	"mcp/oauth",
	"mcp/app",
	"notification/message",
	"presence/update",
}
