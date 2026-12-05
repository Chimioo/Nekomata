package skill

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Skill is one discovered SKILL.md (Plan 10 + pi/OpenCode Agent Skills spec).
type Skill struct {
	Name                   string
	Scope                  string // builtin|global|project|extra
	Path                   string // absolute dir
	Description            string
	DisableModelInvocation bool
	AllowedTools           []string
	License                string
	Compatibility          string
	Broken                 bool
	Warnings               []string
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
	if b, ok := fm["disable-model-invocation"].(bool); ok {
		sk.DisableModelInvocation = b
	}
	if l, ok := fm["license"].(string); ok {
		sk.License = l
	}
	if c, ok := fm["compatibility"].(string); ok {
		sk.Compatibility = c
	}
	if at, ok := fm["allowed-tools"].([]string); ok {
		sk.AllowedTools = at
	} else if atStr, ok := fm["allowed-tools"].(string); ok && atStr != "" {
		sk.AllowedTools = splitList(atStr)
	}
	for k := range fm {
		switch k {
		case "name", "description", "dependencies", "license", "compatibility",
			"metadata", "allowed-tools", "disable-model-invocation", "user-invocable":
		default:
			sk.Warnings = append(sk.Warnings, "unknown field: "+k)
		}
	}
	if len(body) > 32*1024 {
		sk.Warnings = append(sk.Warnings, "body over 32k")
	}
	return sk
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		p = strings.Trim(strings.TrimSpace(p), "\"'")
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// frontmatter parses the ---yaml--- header (Agent Skills / pi / OpenCode spec).
func frontmatter(raw string) (map[string]any, string, bool) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(raw, "---") {
		return nil, "", false
	}
	end := strings.Index(raw[3:], "\n---")
	if end < 0 {
		return nil, "", false
	}
	head := raw[3 : 3+end]
	body := raw[3+end+4:]
	body = strings.TrimPrefix(body, "\n")
	fm := map[string]any{}
	var curListKey string
	for _, rawLine := range strings.Split(head, "\n") {
		if curListKey != "" && strings.HasPrefix(strings.TrimLeft(rawLine, " \t"), "- ") {
			item := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rawLine), "- "))
			item = strings.Trim(item, "\"'")
			prev, _ := fm[curListKey].([]string)
			if item != "" {
				fm[curListKey] = append(prev, item)
			}
			continue
		}
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		curListKey = ""
		// Skip indented metadata subkeys gracefully.
		if strings.HasPrefix(rawLine, "  ") || strings.HasPrefix(rawLine, "\t") {
			continue
		}
		kv := strings.SplitN(line, ":", 2)
		if len(kv) != 2 {
			return nil, "", false
		}
		k := strings.TrimSpace(kv[0])
		v := strings.TrimSpace(kv[1])
		if v == "" {
			curListKey = k
			continue
		}
		v = strings.Trim(v, "\"'")
		if v == "true" {
			fm[k] = true
			continue
		}
		if v == "false" {
			fm[k] = false
			continue
		}
		if strings.HasPrefix(v, "[") {
			v = strings.Trim(v, "[]")
			var arr []string
			for _, p := range strings.Split(v, ",") {
				t := strings.Trim(strings.TrimSpace(p), "\"'")
				if t != "" {
					arr = append(arr, t)
				}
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

var skillNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// ValidName reports whether name conforms to the Agent Skills naming rule.
func ValidName(name string) bool {
	return skillNameRe.MatchString(name) && !strings.Contains(name, "--")
}

// SaveOptions holds fields written to <root>/<name>/SKILL.md.
type SaveOptions struct {
	Description            string
	Body                   string
	DisableModelInvocation bool
	AllowedTools           []string
	License                string
	Compatibility          string
	Scope                  string
}

// SaveSkill writes <rootDir>/<name>/SKILL.md with valid YAML frontmatter and
// returns the parsed Skill.
func SaveSkill(rootDir, name string, opts SaveOptions) (Skill, error) {
	if !ValidName(name) {
		return Skill{}, fmt.Errorf("skill name must match [a-z0-9-] (1-64 chars, no leading/double hyphen)")
	}
	desc := strings.TrimSpace(strings.ReplaceAll(opts.Description, "\n", " "))
	if desc == "" {
		return Skill{}, fmt.Errorf("skill description is required")
	}
	dir := filepath.Join(rootDir, name)
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return Skill{}, err
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return Skill{}, err
	}
	rel, err := filepath.Rel(absRoot, absDir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return Skill{}, fmt.Errorf("invalid skill path")
	}
	if err := os.MkdirAll(absDir, 0755); err != nil {
		return Skill{}, err
	}
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("name: " + name + "\n")
	b.WriteString("description: " + fmt.Sprintf("%q", desc) + "\n")
	if opts.DisableModelInvocation {
		b.WriteString("disable-model-invocation: true\n")
	}
	if len(opts.AllowedTools) > 0 {
		b.WriteString("allowed-tools: " + strings.Join(opts.AllowedTools, ", ") + "\n")
	}
	if l := strings.TrimSpace(opts.License); l != "" {
		b.WriteString("license: " + fmt.Sprintf("%q", l) + "\n")
	}
	if c := strings.TrimSpace(opts.Compatibility); c != "" {
		b.WriteString("compatibility: " + fmt.Sprintf("%q", c) + "\n")
	}
	b.WriteString("---\n\n")
	body := strings.TrimLeft(opts.Body, "\r\n")
	if body != "" {
		b.WriteString(body)
		if !strings.HasSuffix(body, "\n") {
			b.WriteByte('\n')
		}
	}
	target := filepath.Join(absDir, "SKILL.md")
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0644); err != nil {
		return Skill{}, err
	}
	if err := os.Rename(tmp, target); err != nil {
		return Skill{}, err
	}
	scope := opts.Scope
	if scope == "" {
		scope = "global"
	}
	return parse(absDir, scope), nil
}

// DeleteSkill removes <rootDir>/<name> safely inside rootDir.
func DeleteSkill(rootDir, name string) error {
	if !ValidName(name) {
		return fmt.Errorf("invalid skill name: %s", name)
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return err
	}
	absDir, err := filepath.Abs(filepath.Join(rootDir, name))
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(absRoot, absDir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("invalid skill path")
	}
	if _, err := os.Stat(absDir); os.IsNotExist(err) {
		return fmt.Errorf("skill not found: %s", name)
	}
	return os.RemoveAll(absDir)
}
