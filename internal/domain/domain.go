package domain

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"nekomata/internal/idgen"
)

// ID is a ULID string: thread_id, turn_id, item_id, approval_id, memory_id, elicit_id.
type ID string

func NewID() ID { return ID(idgen.Now().String()) }

func NewIDAt(t time.Time) ID { return ID(idgen.NewAt(t).String()) }

func MustID(s string) ID { return ID(s) }

func ValidID(s string) bool { return idgen.Valid(s) }

// ---- Thread ----

type Profile struct {
	ProviderID      string `json:"provider_id"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoning_effort"`
	PermMode        string `json:"perm_mode"`
	SandboxMode     string `json:"sandbox_mode"`
}

type Thread struct {
	ID             string         `json:"id"`
	ProjectID      string         `json:"project_id"`
	Title          string         `json:"title"`
	ParentThreadID *string        `json:"parent_thread_id,omitempty"`
	ForkAtSeq      *int64         `json:"fork_at_seq,omitempty"`
	Profile        Profile        `json:"profile"`
	Overrides      map[string]any `json:"overrides,omitempty"`
	MemoryMode     string         `json:"memory_mode"`
	LastSeq        int64          `json:"last_seq"`
	Archived       int            `json:"archived"`
	CreatedAt      int64          `json:"created_at"`
	UpdatedAt      int64          `json:"updated_at"`
}

type Turn struct {
	ID        string `json:"id"`
	ThreadID  string `json:"thread_id"`
	Status    string `json:"status"`
	Step      int    `json:"step"`
	StartedAt int64  `json:"started_at"`
	EndedAt   *int64 `json:"ended_at,omitempty"`
	SeqStart  *int64 `json:"seq_start,omitempty"`
	SeqEnd    *int64 `json:"seq_end,omitempty"`
}

type Origin string

const (
	OriginUser       Origin = "user"
	OriginModel      Origin = "model"
	OriginTool       Origin = "tool"
	OriginSystem     Origin = "system"
	OriginHook       Origin = "hook"
	OriginMemory     Origin = "memory"
	OriginSkill      Origin = "skill"
	OriginCompaction Origin = "compaction"
)

type ModelRole string

const (
	RoleUser      ModelRole = "user"
	RoleAssistant ModelRole = "assistant"
	RoleTool      ModelRole = "tool"
	RoleNone      ModelRole = ""
)

type Vis int

const (
	VisModel  Vis = 1 << 0
	VisUI     Vis = 1 << 1
	VisSearch Vis = 1 << 2
	VisMemory Vis = 1 << 3
)

type Item struct {
	ID           string         `json:"id"`
	ThreadID     string         `json:"thread_id"`
	Seq          int64          `json:"seq"`
	TurnID       *string        `json:"turn_id,omitempty"`
	Kind         string         `json:"kind"`
	Origin       Origin         `json:"origin"`
	ModelRole    ModelRole      `json:"model_role"`
	Vis          int            `json:"vis"`
	Status       string         `json:"status"`
	SupersededBy *string        `json:"superseded_by,omitempty"`
	AnchorSeq    *int64         `json:"anchor_seq,omitempty"`
	AnchorAfter  bool           `json:"anchor_after"`
	Payload      map[string]any `json:"payload"`
	ProviderData map[string]any `json:"provider_data,omitempty"`
	CreatedAt    int64          `json:"created_at"`
}

const (
	KindUserMessage        = "user_message"
	KindSteering           = "steering"
	KindAssistantMessage   = "assistant_message"
	KindReasoning          = "reasoning"
	KindToolCall           = "tool_call"
	KindToolResult         = "tool_result"
	KindCompaction         = "compaction"
	KindMemoryInjection    = "memory_injection"
	KindEnvironmentContext = "environment_context"
	KindHookInjection      = "hook_injection"
	KindSystemReminder     = "system_reminder"
	KindNotice             = "notice"
	KindApprovalRecord     = "approval_record"
	KindHookRun            = "hook_run"
	KindTurnStats          = "turn_stats"
	KindSkillUsed          = "skill_used"
	KindCheckpoint         = "checkpoint"
	KindBranchMarker       = "branch_marker"
)

type kindSpec struct {
	Origin Origin
	Role   ModelRole
	Vis    int
}

var kindTable = map[string]kindSpec{
	KindUserMessage:        {OriginUser, RoleUser, int(VisModel | VisUI | VisSearch | VisMemory)},
	KindSteering:           {OriginUser, RoleUser, int(VisModel | VisUI | VisSearch | VisMemory)},
	KindAssistantMessage:   {OriginModel, RoleAssistant, int(VisModel | VisUI | VisSearch)},
	KindReasoning:          {OriginModel, RoleAssistant, int(VisModel | VisUI)},
	KindToolCall:           {OriginModel, RoleAssistant, int(VisModel | VisUI)},
	KindToolResult:         {OriginTool, RoleTool, int(VisModel | VisUI)},
	KindCompaction:         {OriginCompaction, RoleUser, int(VisModel | VisUI)},
	KindMemoryInjection:    {OriginMemory, RoleUser, int(VisModel | VisUI)},
	KindEnvironmentContext: {OriginSystem, RoleUser, int(VisModel)},
	KindHookInjection:      {OriginHook, RoleUser, int(VisModel | VisUI)},
	KindSystemReminder:     {OriginSystem, RoleUser, int(VisModel)},
	KindNotice:             {OriginSystem, RoleNone, int(VisUI)},
	KindApprovalRecord:     {OriginSystem, RoleNone, int(VisUI)},
	KindHookRun:            {OriginHook, RoleNone, int(VisUI)},
	KindTurnStats:          {OriginSystem, RoleNone, int(VisUI)},
	KindSkillUsed:          {OriginSkill, RoleNone, int(VisUI)},
	KindCheckpoint:         {OriginSystem, RoleNone, int(VisUI)},
	KindBranchMarker:       {OriginSystem, RoleNone, int(VisUI)},
}

func Kinds() []string {
	out := make([]string, 0, len(kindTable))
	for k := range kindTable {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func DefaultVis(kind string) (int, bool) {
	s, ok := kindTable[kind]
	if !ok {
		return 0, false
	}
	return s.Vis, true
}

func ValidateThread(t Thread) error {
	if t.ID == "" {
		return fmt.Errorf("thread.id required")
	}
	if t.ProjectID == "" {
		return fmt.Errorf("thread.project_id required")
	}
	switch t.MemoryMode {
	case "", "inherit", "on", "off":
	default:
		return fmt.Errorf("thread.memory_mode invalid: %s", t.MemoryMode)
	}
	if t.Archived < 0 || t.Archived > 2 {
		return fmt.Errorf("thread.archived invalid: %d", t.Archived)
	}
	if t.LastSeq < 0 {
		return fmt.Errorf("thread.last_seq negative")
	}
	return nil
}

func ValidateItem(it Item) error {
	spec, ok := kindTable[it.Kind]
	if !ok {
		return fmt.Errorf("unknown kind: %s", it.Kind)
	}
	if it.Origin != spec.Origin {
		return fmt.Errorf("kind %s: origin must be %s, got %s", it.Kind, spec.Origin, it.Origin)
	}
	if it.ModelRole != spec.Role {
		return fmt.Errorf("kind %s: model_role must be %q, got %q", it.Kind, spec.Role, it.ModelRole)
	}
	if it.Vis < 0 || it.Vis > 15 {
		return fmt.Errorf("vis out of range 0..15: %d", it.Vis)
	}
	if it.Vis == 0 {
		return fmt.Errorf("vis must be non-zero")
	}
	switch it.Status {
	case "in_progress", "completed", "failed", "cancelled", "interrupted":
	default:
		return fmt.Errorf("invalid status: %s", it.Status)
	}
	if it.Payload == nil {
		return fmt.Errorf("payload required")
	}
	if err := validatePayload(it.Kind, it.Payload); err != nil {
		return err
	}
	if it.AnchorSeq != nil && it.Kind != KindCompaction {
		return fmt.Errorf("anchor_seq only allowed on compaction")
	}
	if it.AnchorAfter && it.Kind != KindCompaction {
		return fmt.Errorf("anchor_after only allowed on compaction")
	}
	if it.Status == "in_progress" && it.SupersededBy != nil {
		return fmt.Errorf("in_progress item cannot be superseded")
	}
	if it.ModelRole == RoleNone && it.Vis&int(VisModel) != 0 {
		return fmt.Errorf("model_role empty but vis marks MODEL")
	}
	if it.Kind == KindToolResult {
		errText, _ := it.Payload["error"].(string)
		text, _ := it.Payload["text"].(string)
		if errText != "" && text != "" {
			return fmt.Errorf("tool_result: error and text are mutually exclusive")
		}
		if ok, _ := it.Payload["ok"].(bool); !ok && errText == "" {
			return fmt.Errorf("tool_result: failed result requires error")
		}
	}
	if it.Kind == KindCompaction {
		if err := validateCompaction(it); err != nil {
			return err
		}
	}
	return nil
}

func validateCompaction(it Item) error {
	covers, ok := it.Payload["covers"].([]any)
	if !ok {
		if cov, ok2 := it.Payload["covers"].([]int64); ok2 {
			covers = make([]any, len(cov))
			for i, v := range cov {
				covers[i] = v
			}
		} else {
			return fmt.Errorf("compaction.covers must be [from,to]")
		}
	}
	if len(covers) != 2 {
		return fmt.Errorf("compaction.covers must be [from,to]")
	}
	from, ok1 := toInt64(covers[0])
	to, ok2 := toInt64(covers[1])
	if !ok1 || !ok2 || from <= 0 || to < from {
		return fmt.Errorf("compaction.covers invalid: %v", covers)
	}
	anchor, ok := toInt64(it.Payload["anchor_seq"])
	if !ok || anchor != to {
		return fmt.Errorf("compaction.anchor_seq must equal covers[1]")
	}
	if it.AnchorSeq == nil || *it.AnchorSeq != to {
		return fmt.Errorf("compaction item.AnchorSeq must equal covers[1]")
	}
	return nil
}

func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	}
	return 0, false
}

// ValidateTransition enforces append-only history: only in_progress -> terminal
// and the single compaction.payload.reverted false->true exception (Plan 02 §3).
func ValidateTransition(old, new Item) error {
	if old.ID != new.ID {
		return fmt.Errorf("transition: id changed")
	}
	if old.Status == new.Status {
		if old.Kind == KindCompaction {
			oldRev, _ := old.Payload["reverted"].(bool)
			newRev, _ := new.Payload["reverted"].(bool)
			if !oldRev && newRev {
				return nil
			}
		}
		return fmt.Errorf("transition: status unchanged")
	}
	switch old.Status {
	case "in_progress":
		switch new.Status {
		case "completed", "failed", "cancelled", "interrupted":
			return nil
		}
		return fmt.Errorf("transition: invalid %s -> %s", old.Status, new.Status)
	case "completed", "failed", "cancelled", "interrupted":
		return fmt.Errorf("transition: terminal state %s is immutable", old.Status)
	}
	return fmt.Errorf("transition: unknown old status %s", old.Status)
}

// IsUserAuthored reports whether the item's content came from the user.
func IsUserAuthored(it Item) bool { return it.Origin == OriginUser }

// CoveredBy returns items covered by a compaction payload's closed [from,to].
func CoveredBy(items []Item, p map[string]any) []Item {
	covers, _ := p["covers"].([]any)
	if len(covers) != 2 {
		if c, ok := p["covers"].([]int64); ok && len(c) == 2 {
			covers = []any{c[0], c[1]}
		} else {
			return nil
		}
	}
	from, ok1 := toInt64(covers[0])
	to, ok2 := toInt64(covers[1])
	if !ok1 || !ok2 {
		return nil
	}
	var out []Item
	for _, it := range items {
		if it.Seq >= from && it.Seq <= to {
			out = append(out, it)
		}
	}
	return out
}

func validatePayload(kind string, p map[string]any) error {
	req := func(keys ...string) error {
		for _, k := range keys {
			if _, ok := p[k]; !ok {
				return fmt.Errorf("kind %s: payload.%s required", kind, k)
			}
		}
		return nil
	}
	switch kind {
	case KindUserMessage, KindSteering, KindAssistantMessage:
		return req("text")
	case KindReasoning:
		return req("text", "provider")
	case KindToolCall:
		return req("name", "args_json", "call_id")
	case KindToolResult:
		return req("call_id", "name", "ok", "text")
	case KindCompaction:
		return req("summary", "covers", "anchor_seq")
	case KindMemoryInjection:
		return req("text")
	case KindEnvironmentContext:
		return req("cwd", "os", "shell", "date", "sandbox", "executor_id")
	case KindHookInjection:
		return req("hook", "event", "text")
	case KindSystemReminder:
		return req("text", "policy")
	case KindNotice:
		return req("level", "text")
	case KindApprovalRecord:
		return req("approvalId", "tool", "decision", "by")
	case KindHookRun:
		return req("hook", "event", "exitCode", "latencyMs", "decision")
	case KindTurnStats:
		return req("tokens", "costMicro", "latencyMs", "steps")
	case KindSkillUsed:
		return req("skill", "path")
	case KindCheckpoint:
		return req("label")
	case KindBranchMarker:
		return req("fromThread", "atSeq")
	}
	return nil
}

func SortForProjection(items []Item) []Item {
	// Store order is already projection order in the common case; avoid
	// copying the (large) item slice just to prove it. Callers treat the
	// result as read-only.
	sorted := true
	for i := 1; i < len(items); i++ {
		if projectionLess(items[i], items[i-1]) {
			sorted = false
			break
		}
	}
	if sorted {
		return items
	}
	out := append([]Item(nil), items...)
	sort.SliceStable(out, func(i, j int) bool { return projectionLess(out[i], out[j]) })
	return out
}

func projectionLess(a, b Item) bool {
	ai := a.Seq
	if a.AnchorSeq != nil {
		ai = *a.AnchorSeq
	}
	bi := b.Seq
	if b.AnchorSeq != nil {
		bi = *b.AnchorSeq
	}
	if ai != bi {
		return ai < bi
	}
	if a.AnchorAfter != b.AnchorAfter {
		return !a.AnchorAfter && b.AnchorAfter
	}
	return a.Seq < b.Seq
}

func VisibleForModel(it Item) bool {
	if it.SupersededBy != nil {
		return false
	}
	if it.ModelRole == RoleNone {
		return false
	}
	return it.Vis&int(VisModel) != 0
}

func VisibleForUI(it Item) bool {
	return it.Vis&int(VisUI) != 0
}

func WrapFragment(kind string, ver int, body string) string {
	// String concatenation beats fmt.Sprintf on this hot path (every
	// projected message passes through here); the format is fixed.
	return "<nekomata:fragment kind='" + kind + "' v='" + strconv.Itoa(ver) + "'>\n\n" + body + "\n\n</nekomata:fragment>"
}

var (
	openTagRe  = regexp.MustCompile(`(?i)<nekomata:`)
	closeTagRe = regexp.MustCompile(`(?i)</nekomata`)
)

// EscapeFragment neutralizes fragment tag forgery (Plan 05 §4):
// every case variant of "<nekomata:" and "</nekomata" becomes entity-escaped
// so untrusted text can never close or spoof a system fragment.
func EscapeFragment(s string) string {
	// Fast path: without '<' neither pattern can match, and most message
	// bodies contain no angle brackets at all. This keeps the two regex
	// scans off the projection hot path.
	if strings.IndexByte(s, '<') < 0 {
		return s
	}
	s = closeTagRe.ReplaceAllString(s, "</nekomata&#58;")
	return openTagRe.ReplaceAllString(s, "<nekomata&#58;")
}

type Lifetime string

const (
	LifetimeOnce            Lifetime = "once"
	LifetimeUntilCompaction Lifetime = "until_compaction"
	LifetimeEachRequest     Lifetime = "each_request"
)

type Placement string

const (
	PlacementSystemPrefix Placement = "system_prefix"
	PlacementHistoryStart Placement = "history_start"
	PlacementTriggerPoint Placement = "trigger_point"
	PlacementHistoryEnd   Placement = "history_end"
	PlacementToolsField   Placement = "tools_field"
)

type FragCtx struct {
	Thread Thread
	Items  []Item
	Config map[string]any
	Now    int64
}

type FragmentDef struct {
	ID          string
	Placement   Placement
	Role        ModelRole
	Lifetime    Lifetime
	CacheClass  string
	TemplateVer int
	UIHint      string
	DefaultVis  Vis
	Render      func(ctx FragCtx) (string, error)
}

var BuiltinFragmentIDs = []string{
	"base_system",
	"project_instructions",
	"tool_defs",
	"skill_catalog",
	"environment_context",
	"memory_injection",
	"compaction_summary",
	"hook_context",
	"steering",
	"system_reminder",
}

var _ = time.Now
