package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Server is one configured MCP endpoint (Plan 09 S2).
// All fields are guarded by Manager.mu; Server carries no lock itself.
type Server struct {
	ID         string
	Transport  string // stdio|http
	URL        string
	Command    string
	Args       []string
	Approval   string // ask|always_allow
	ToolsAllow []string
	ToolsDeny  []string
	Enabled    bool
	Status     string // disabled|starting|ready|auth_required|failed
	toolCache  []ToolDef
	wireToReal map[string]string
}

// ToolDef is one remote tool.
type ToolDef struct {
	Name        string
	Description string
	Schema      string
}

// Client is the injectable transport (real SDK client or fake, Plan 09 S1).
type Client interface {
	ListTools(ctx context.Context) ([]ToolDef, error)
	CallTool(ctx context.Context, name string, args string) (string, error)
}

// Manager owns server lifecycle + namespaced registry (Plan 09 S3-S4).
type Manager struct {
	mu      sync.Mutex
	servers map[string]*Server
	clients map[string]Client
	generation int64 // bumped when any directory changes (new-Turn snapshot)
}

func NewManager() *Manager {
	return &Manager{servers: map[string]*Server{}, clients: map[string]Client{}}
}

func (m *Manager) Add(s Server, c Client) {
	if s.Approval == "" {
		s.Approval = "ask" // default ask (Plan 09 S4)
	}
	if s.Status == "" {
		if s.Enabled {
			s.Status = "starting"
		} else {
			s.Status = "disabled"
		}
	}
	s.wireToReal = map[string]string{}
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := s
	m.servers[s.ID] = &cp
	if c != nil {
		m.clients[s.ID] = c
	}
}

func (m *Manager) SetStatus(id, status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.servers[id]; ok {
		s.Status = status
	}
}

// Refresh pulls tool lists (new-Turn snapshot semantics: caller swaps registries per Turn).
func (m *Manager) Refresh(ctx context.Context) error {
	m.mu.Lock()
	type job struct {
		id string
		s  *Server
		c  Client
	}
	var jobs []job
	for id, s := range m.servers {
		jobs = append(jobs, job{id, s, m.clients[id]})
	}
	m.mu.Unlock()
	for _, j := range jobs {
		m.mu.Lock()
		enabled, status := j.s.Enabled, j.s.Status
		m.mu.Unlock()
		if j.c == nil || !enabled || (status != "ready" && status != "starting") {
			continue
		}
		tools, err := j.c.ListTools(ctx)
		if err != nil {
			m.SetStatus(j.id, "failed")
			continue
		}
		filtered := filterTools(tools, j.s.ToolsAllow, j.s.ToolsDeny)
		m.mu.Lock()
		changed := dirChanged(j.s.toolCache, filtered)
		j.s.toolCache = filtered
		for _, t := range filtered {
			j.s.wireToReal[WireName(j.id, t.Name)] = t.Name
		}
		if changed { m.generation++ }
		j.s.Status = "ready"
		m.mu.Unlock()
	}
	return nil
}

// Tools returns the merged namespaced directory: mcp__server__tool.
func (m *Manager) Tools() []NamespacedTool {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []NamespacedTool
	for _, s := range m.servers {
		if !s.Enabled || s.Status != "ready" {
			continue
		}
		for _, t := range s.toolCache {
			out = append(out, NamespacedTool{
				Wire: WireName(s.ID, t.Name), Server: s.ID, Real: t.Name,
				Description: t.Description, NeedsApproval: s.Approval == "ask",
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Wire < out[j].Wire })
	return out
}

// NamespacedTool is one registry entry.
type NamespacedTool struct {
	Wire          string
	Server        string
	Real          string
	Description   string
	NeedsApproval bool // ask => serial (Plan 07 S1)
}

// WireName cleans per the frozen rule (lowercase, illegal->_, >64 truncate+hash).
func WireName(server, tool string) string {
	return CleanName("mcp__" + server + "__" + tool)
}

// CleanName mirrors tool.CleanName without importing tool (dependency rule).
func CleanName(name string) string {
	lower := strings.ToLower(name)
	var b strings.Builder
	for _, r := range lower {
		if (r >= 97 && r <= 122) || (r >= 48 && r <= 57) || r == 95 {
			b.WriteRune(r)
		} else {
			b.WriteRune(95)
		}
	}
	s := b.String()
	if len(s) <= 64 {
		return s
	}
	sum := sha256.Sum256([]byte(name))
	return s[:56] + "_" + hex.EncodeToString(sum[:])[:7]
}

// RealName resolves wire->real for dispatch.
func (m *Manager) RealName(wire string) (server, real string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, s := range m.servers {
		if r, ok2 := s.wireToReal[wire]; ok2 {
			return id, r, true
		}
	}
	return "", "", false
}

func filterTools(tools []ToolDef, allow, deny []string) []ToolDef {
	var out []ToolDef
	for _, t := range tools {
		denied := false
		for _, p := range deny {
			if ok, _ := filepath.Match(p, t.Name); ok {
				denied = true
				break
			}
		}
		if denied {
			continue
		}
		if len(allow) > 0 {
			ok := false
			for _, p := range allow {
				if m, _ := filepath.Match(p, t.Name); m {
					ok = true
					break
				}
			}
			if !ok {
				continue
			}
		}
		out = append(out, t)
	}
	return out
}

var _ = fmt.Sprint

// Generation reports the directory version; agent snapshots per Turn (Plan 09 S3).
func (m *Manager) Generation() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.generation
}

func (m *Manager) bumpGeneration() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.generation++
}

func dirChanged(a, b []ToolDef) bool {
	if len(a) != len(b) { return true }
	for i := range a { if a[i].Name != b[i].Name { return true } }
	return false
}
