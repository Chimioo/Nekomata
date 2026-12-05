package gateway

import (
	"sync"
	"time"

	"nekomata/internal/domain"
)

// Approval is one pending S->C request (Plan 01 S5, 13 S4).
// M1: in-memory state machine with atomic first-responder-wins CAS.
// Persistence to the approvals table lands in M2 alongside session replay.
type Approval struct {
	ID         string
	ThreadID   string
	Tool       string
	Kind       string // tool|pair|trust
	Status     string // pending|approved|denied|expired
	Request    map[string]any
	Response   map[string]any
	CreatedAt  int64
	ResolvedAt int64
	Winner     string
}

// Elicit is one pending ask_user round (infinite pending, preemptible only).
type Elicit struct {
	ID         string
	ThreadID   string
	Schema     map[string]any
	Prompt     string
	Status     string // pending|answered|cancelled
	Response   map[string]any
	CreatedAt  int64
	ResolvedAt int64
}

type Approvals struct {
	mu      sync.Mutex
	items   map[string]*Approval
	elicits map[string]*Elicit
	// ApprovalTimeout applies to tool-approvals only (default 5min -> deny).
	// Elicit never auto-expires (Plan 01 S5, 06 S3).
	ApprovalTimeout time.Duration
	now             func() int64
	// OnPersist mirrors the race to the store for replay (Plan 01 S8).
	// Memory CAS stays authoritative; persistence is best-effort.
	OnPersist func(a Approval)
	OnResolve func(a Approval)
	// Elicitation mirror hooks (separate table, Plan 01 §5).
	OnPersistElicit func(e Elicit)
	OnResolveElicit func(e Elicit)
}

func NewApprovals() *Approvals {
	return &Approvals{
		items:           map[string]*Approval{},
		elicits:         map[string]*Elicit{},
		ApprovalTimeout: 5 * time.Minute,
		now:             func() int64 { return time.Now().UTC().UnixMilli() },
	}
}

// FindPendingID returns the newest pending approval of kind, if any. Used to
// keep a threadless trust request stable across create/attach retries.
// When projectID != "" it filters trust approvals to that project so one
// workspace cannot reuse another's pending request.
func (a *Approvals) FindPendingID(kind string) string {
	return a.FindPendingIDFor(kind, "")
}

// FindPendingIDFor is FindPendingID with optional project isolation.
func (a *Approvals) FindPendingIDFor(kind, projectID string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var newest *Approval
	for _, ap := range a.items {
		if ap.Kind != kind || ap.Status != "pending" {
			continue
		}
		if projectID != "" && kind == "trust" {
			pid, _ := ap.Request["project_id"].(string)
			if pid == "" {
				pid = "default"
			}
			if pid != projectID {
				continue
			}
		}
		if newest == nil || ap.CreatedAt >= newest.CreatedAt {
			newest = ap
		}
	}
	if newest == nil {
		return ""
	}
	return newest.ID
}

// maxApprovals bounds the in-memory race table (Plan 01 S8 replay covers
// persistence). Resolved entries evict oldest-first; pending never evicts.
const maxApprovals = 2048
const maxElicits = 512

func evictResolved(items map[string]*Approval, keep int) {
	for len(items) > keep {
		var oldest string
		var oldestAt int64
		first := true
		for id, ap := range items {
			if ap.Status == "pending" {
				continue
			}
			if first || ap.ResolvedAt < oldestAt {
				oldest, oldestAt, first = id, ap.ResolvedAt, false
			}
		}
		if oldest == "" {
			return
		}
		delete(items, oldest)
	}
}

// Request creates a pending approval and returns its ID.
func (a *Approvals) Request(threadID, tool, kind string, req map[string]any) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	evictResolved(a.items, maxApprovals-1)
	id := string(domain.NewID())
	a.items[id] = &Approval{
		ID: id, ThreadID: threadID, Tool: tool, Kind: kind,
		Status: "pending", Request: req, CreatedAt: a.now(),
	}
	if a.OnPersist != nil {
		snap := *a.items[id]
		go a.OnPersist(snap)
	}
	return id
}

// Respond atomically resolves pending->decided; losers get ok=false.
func (a *Approvals) Respond(id string, approved bool, device string, resp map[string]any) (bool, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ap, ok := a.items[id]
	if !ok {
		return false, "not_found"
	}
	if ap.Status != "pending" {
		return false, ap.Status
	}
	if approved {
		ap.Status = "approved"
	} else {
		ap.Status = "denied"
	}
	ap.Winner = device
	ap.Response = resp
	ap.ResolvedAt = a.now()
	snap := *ap
	if a.OnResolve != nil {
		go a.OnResolve(snap)
	}
	return true, ap.Status
}

// SweepExpires marks tool-approvals past the timeout as expired (deny semantics upstream).
func (a *Approvals) SweepExpires() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	now := a.now()
	for id, ap := range a.items {
		if ap.Status != "pending" || ap.Kind == "elicit" {
			continue
		}
		if now-ap.CreatedAt > int64(a.ApprovalTimeout/time.Millisecond) {
			ap.Status = "expired"
			ap.ResolvedAt = now
			out = append(out, id)
			snap := *ap
			if a.OnResolve != nil {
				go a.OnResolve(snap)
			}
		}
	}
	return out
}

func (a *Approvals) Get(id string) (Approval, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ap, ok := a.items[id]
	if !ok {
		return Approval{}, false
	}
	return *ap, true
}

// Elicit lifecycle: request is infinite-pending; respond wins once; interrupt cancels.
func (a *Approvals) ElicitRequest(threadID string, schema map[string]any, prompt string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	for len(a.elicits) >= maxElicits {
		var oldest string
		var oldestAt int64
		first := true
		for id, e := range a.elicits {
			if e.Status == "pending" {
				continue
			}
			if first || e.ResolvedAt < oldestAt {
				oldest, oldestAt, first = id, e.ResolvedAt, false
			}
		}
		if oldest == "" {
			break
		}
		delete(a.elicits, oldest)
	}
	id := string(domain.NewID())
	a.elicits[id] = &Elicit{
		ID: id, ThreadID: threadID, Schema: schema, Prompt: prompt,
		Status: "pending", CreatedAt: a.now(),
	}
	if a.OnPersistElicit != nil {
		snap := *a.elicits[id]
		go a.OnPersistElicit(snap)
	}
	return id
}

func (a *Approvals) ElicitRespond(id string, resp map[string]any) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	e, ok := a.elicits[id]
	if !ok || e.Status != "pending" {
		return false
	}
	e.Status = "answered"
	e.Response = resp
	e.ResolvedAt = a.now()
	if a.OnResolveElicit != nil {
		snap := *e
		go a.OnResolveElicit(snap)
	}
	return true
}

func (a *Approvals) GetElicit(id string) (Elicit, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e, ok := a.elicits[id]
	if !ok {
		return Elicit{}, false
	}
	return *e, true
}

func (a *Approvals) ElicitCancelID(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	e, ok := a.elicits[id]
	if !ok || e.Status != "pending" {
		return false
	}
	e.Status = "cancelled"
	e.ResolvedAt = a.now()
	return true
}

func (a *Approvals) ElicitCancel(threadID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, e := range a.elicits {
		if e.ThreadID == threadID && e.Status == "pending" {
			e.Status = "cancelled"
			e.ResolvedAt = a.now()
			n++
		}
	}
	return n
}
