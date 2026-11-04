package ctxeng

import (
	"strings"

	"nekomata/internal/domain"
)

// SkillEntry is one catalog line (Plan 10 S4). It mirrors skill.Skill without
// importing the skill package (dependency rule: ctxeng + domain only).
type SkillEntry struct {
	Name        string
	Description string
	Path        string
}

// SetSkills replaces the catalog snapshot (next Turn takes effect).
func (e *engine) SetSkills(skills []SkillEntry) {
	e.skillsMu.Lock()
	e.skills = append([]SkillEntry(nil), skills...)
	e.skillsMu.Unlock()
}

// renderSkillCatalog builds the skill_catalog fragment (Plan 05 S6 order:
// base_system, project_instructions, skill_catalog, tool_defs, history).
// Descriptions are truncated to 80 chars and escaped against prompt injection.
func renderSkillCatalog(skills []SkillEntry) string {
	if len(skills) == 0 {
		return ""
	}
	var b strings.Builder
	for _, s := range skills {
		desc := s.Description
		if len([]rune(desc)) > 80 {
			desc = string([]rune(desc)[:80])
		}
		line := "- " + s.Name + ": " + desc + " (" + s.Path + ")"
		b.WriteString(domain.EscapeFragment(line))
		b.WriteByte(10)
	}
	return domain.WrapFragment("skill_catalog", 1, strings.TrimSuffix(b.String(), "\n"))
}
