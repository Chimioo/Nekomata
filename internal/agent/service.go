package agent

import (
	"sync"

	"nekomata/api"
	"nekomata/internal/config"
	"nekomata/internal/exec"
	"nekomata/internal/hook"
	"nekomata/internal/mcp"
	"nekomata/internal/memory"
	"nekomata/internal/skill"
	"nekomata/internal/snapshot"
	"nekomata/internal/workspace"
)

// Service adapts Runtime + supporting services to api.CoreService and
// api.AdvancedCore (keeps gateway decoupled from agent internals).
type Service struct {
	R         *Runtime
	Cfg       *config.Service
	Secrets   *config.SecretStore
	Memory    *memory.Service
	MCP       *mcp.Manager
	Skills    []skill.Skill
	Hooks     *hook.Engine
	HooksCfg  []hook.Hook
	Workspace exec.WorkspaceSession
	WsManager *workspace.Manager
	BlobDir   string
	ProjectID string
	// OAuthDoer issues IdP HTTP calls for the MCP device/code flows
	// (Plan 09 §6); nil uses http.DefaultClient.
	OAuthDoer          mcp.HTTPDoer
	ProjectRoot        string
	Home               string
	Fingerprint        string
	Trusted            bool
	ConfiguredPermMode string

	mu        sync.Mutex
	sinks     map[string]func(threadID, method string, params map[string]any)
	reqIDs    map[string]reqIDRec
	uploads   map[string]*blobUpload
	snapshots map[string]*snapshot.Engine
}

type reqIDRec struct {
	turnID string
	at     int64
}

type blobUpload struct {
	mime  string
	parts map[int][]byte
}

var _ api.AdvancedCore = (*Service)(nil)

// NewService wires events and returns a ready Service.
func NewService(rt *Runtime) *Service {
	s := &Service{R: rt}
	s.wire()
	return s
}

func (s *Service) wire() {
	if s.R == nil {
		return
	}
	s.R.EventSink = s.Broadcast
	s.R.OnTurnStart = s.onTurnStartSnapshot
	s.R.OnTurnEnd = s.onTurnEndSnapshot
	s.R.OnToolComplete = s.onToolCompleteDiff
	if s.Cfg != nil {
		_ = s.Cfg
	}
}
