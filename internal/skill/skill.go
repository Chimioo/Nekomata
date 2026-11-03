package skill

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Skill is one discovered SKILL.md (Plan 10).
type Skill struct {
	Name        string
	Scope       string // builtin|global|project|extra
	Path        string // absolute dir
	Description string
	Broken      bool
	Warnings    []string
}

// Discover scans roots in priority order (later = higher priority override).
// roots: ordered (builtin, global, project, extra...) with scope labels.
func Discover(roots []Root) []Skill {
	byName := map[string]Skill{}
	order := map[string]int{}
	for i, r := range roots {
		entries, _ := os.ReadDir(r.Dir)
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			dir := filepath.Join(r.Dir, e.Name())
			sk := parse(dir, r.Scope)
			if prev, ok := byName[sk.Name]; ok && order[prev.Scope] > i {
				continue
			}
			byName[sk.Name] = sk
			order[sk.Name] = i
		}
	}
	out := make([]Skill, 0, len(byName))
	for _, s := range byName {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Root is one scan location.
type Root struct {
	Scope string
	Dir   string
}

func parse(dir, scope string) Skill {
	name := filepath.Base(dir)
	sk := Skill{Name: name, Scope: scope, Path: dir}
	raw, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		sk.Broken = true
		sk.Warnings = append(sk.Warnings, "missing SKILL.md")
		return sk
	}
	fm, body, ok := frontmatter(string(raw))
	if !ok {
		sk.Broken = true
		sk.Warnings = append(sk.Warnings, "bad frontmatter")
		return sk
	}
	if n, ok := fm["name"].(string); ok && n != "" && n != name {
		sk.Warnings = append(sk.Warnings, fmt.Sprintf("name mismatch: %s != dir %s", n, name))
	}
	if d, ok := fm["description"].(string); ok && d != "" {
		sk.Description = d
	} else {
		sk.Warnings = append(sk.Warnings, "missing description")
	}
	for k := range fm {
		if k != "name" && k != "description" && k != "dependencies" {
			sk.Warnings = append(sk.Warnings, "unknown field: "+k)
		}
	}
	if len(body) > 32*1024 {
		sk.Warnings = append(sk.Warnings, "body over 32k")
	}
	return sk
}

// frontmatter parses the minimal ---yaml--- header (name/description/dependencies only).
func frontmatter(raw string) (map[string]any, string, bool) {
	if !strings.HasPrefix(raw, "---") {
		return nil, "", false
	}
	end := strings.Index(raw[3:], "\n---")
	if end < 0 {
		return nil, "", false
	}
	head := raw[3 : 3+end]
	body := raw[3+end+4:]
	fm := map[string]any{}
	for _, line := range strings.Split(head, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		kv := strings.SplitN(line, ":", 2)
		if len(kv) != 2 {
			return nil, "", false
		}
		k := strings.TrimSpace(kv[0])
		v := strings.TrimSpace(kv[1])
		v = strings.Trim(v, "\"'")
		if strings.HasPrefix(v, "[") {
			v = strings.Trim(v, "[]")
			var arr []string
			for _, p := range strings.Split(v, ",") {
				arr = append(arr, strings.Trim(strings.TrimSpace(p), "\"'"))
			}
			fm[k] = arr
			continue
		}
		fm[k] = v
	}
	return fm, body, true
}

// Catalog renders the skill_catalog lines (sorted, escaped by caller) with budget.
// Drops in order builtin->global->extra, project last (Plan 10 S4).
func Catalog(skills []Skill, maxEntries int) []Skill {
	if maxEntries > 0 && len(skills) > maxEntries {
		// drop low priority first
		rank := func(s string) int {
			switch s {
			case "builtin":
				return 0
			case "global":
				return 1
			case "extra":
				return 2
			case "project":
				return 3
			}
			return 4
		}
		cp := append([]Skill(nil), skills...)
		sort.SliceStable(cp, func(i, j int) bool { return rank(cp[i].Scope) < rank(cp[j].Scope) })
		keep := cp[len(cp)-maxEntries:]
		sort.Slice(keep, func(i, j int) bool { return keep[i].Name < keep[j].Name })
		return keep
	}
	return skills
}

// IsSkillPath reports whether path is inside a skill root (for skill_used marking).
func IsSkillPath(path string, roots []Root) (string, bool) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	for _, r := range roots {
		rabs, err := filepath.Abs(r.Dir)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(rabs, abs)
		if err != nil {
			continue
		}
		if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			parts := strings.Split(rel, string(filepath.Separator))
			if len(parts) > 0 {
				return parts[0], true
			}
		}
	}
	return "", false
}
