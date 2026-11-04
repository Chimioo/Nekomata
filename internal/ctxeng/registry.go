package ctxeng

import (
	"fmt"

	"nekomata/internal/domain"
)

// Registry is the fragment registry (Plan 05 S2).
type Registry struct {
	defs map[string]domain.FragmentDef
}

func NewRegistry() *Registry { return &Registry{defs: map[string]domain.FragmentDef{}} }

// Register enforces unique IDs; whitelist IDs need no pre-registration check.
func (r *Registry) Register(d domain.FragmentDef) error {
	if d.ID == "" {
		return fmt.Errorf("fragment id required")
	}
	if _, ok := r.defs[d.ID]; ok {
		return fmt.Errorf("duplicate fragment: %s", d.ID)
	}
	r.defs[d.ID] = d
	return nil
}

type RenderedFrag struct {
	ID          string
	Text        string
	Role        domain.ModelRole
	Placement   domain.Placement
	CacheClass  string
	TemplateVer int
}

func (r *Registry) Render(id string, ctx domain.FragCtx) (RenderedFrag, error) {
	d, ok := r.defs[id]
	if !ok {
		return RenderedFrag{}, fmt.Errorf("unknown fragment: %s", id)
	}
	if d.Render == nil {
		return RenderedFrag{}, fmt.Errorf("fragment %s has no renderer", id)
	}
	text, err := d.Render(ctx)
	if err != nil {
		return RenderedFrag{}, err
	}
	return RenderedFrag{
		ID: id, Text: domain.WrapFragment(id, d.TemplateVer, text),
		Role: d.Role, Placement: d.Placement,
		CacheClass: d.CacheClass, TemplateVer: d.TemplateVer,
	}, nil
}

// ProjectForUI returns UI nodes: vis&UI only, no merging, collapsedUnder marking.
type UINode struct {
	ID             string
	Kind           string
	Text           string
	CollapsedUnder *string
	Unknown        bool
	Raw            map[string]any
}

func ProjectForUI(items []domain.Item) []UINode {
	sorted := domain.SortForProjection(items)
	var out []UINode
	for _, it := range sorted {
		if !domain.VisibleForUI(it) {
			continue
		}
		if it.SupersededBy != nil {
			out = append(out, UINode{ID: it.ID, Kind: it.Kind, CollapsedUnder: it.SupersededBy})
			continue
		}
		text := ""
		if v, ok := it.Payload["text"].(string); ok {
			text = v
		} else if v, ok := it.Payload["summary"].(string); ok {
			text = v
		}
		known := false
		for _, k := range domain.Kinds() {
			if k == it.Kind {
				known = true
				break
			}
		}
		out = append(out, UINode{ID: it.ID, Kind: it.Kind, Text: text, Unknown: !known, Raw: it.Payload})
	}
	return out
}
