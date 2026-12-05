package workspace

import (
	"context"

	"nekomata/internal/sandbox"
)

// Resolver routes every tool/FS path through the calling turn's workspace.
// It satisfies tool.Resolver + tool.WriteResolver without importing tool:
// any type with Resolve/ResolveForWrite qualifies structurally.
type Resolver struct {
	Manager       *Manager
	Home          string
	ReadOnlyRoots func() []string
	DenyList      func() []string
}

func (r *Resolver) sessionFor(ctx context.Context) sandbox.WorkspaceSession {
	id := WorkspaceIDFrom(ctx)
	root := r.Manager.PathForOrDefault(id)
	var ro []string
	if r.ReadOnlyRoots != nil {
		ro = r.ReadOnlyRoots()
	}
	var deny []string
	if r.DenyList != nil {
		deny = r.DenyList()
	}
	return sandbox.WorkspaceSession{Roots: []string{root}, ReadOnlyRoots: ro, DenyList: deny}
}

// Resolve guards a read path against the current workspace roots.
func (r *Resolver) Resolve(p string) (string, error) {
	return r.sessionFor(context.Background()).Resolve(p)
}

// ResolveContext guards using the workspace bound in ctx (per-turn).
func (r *Resolver) ResolveContext(ctx context.Context, p string) (string, error) {
	return r.sessionFor(ctx).Resolve(p)
}

// ResolveForWrite guards a write path (read-only roots rejected).
func (r *Resolver) ResolveForWrite(p string) (string, error) {
	return r.sessionFor(context.Background()).ResolveForWrite(p)
}

// ResolveForWriteContext guards a write with the ctx workspace.
func (r *Resolver) ResolveForWriteContext(ctx context.Context, p string) (string, error) {
	return r.sessionFor(ctx).ResolveForWrite(p)
}
