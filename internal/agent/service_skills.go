package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"nekomata/internal/config"
	"nekomata/internal/ctxeng"
	"nekomata/internal/errx"
	"nekomata/internal/skill"
)

// RefreshSkills swaps the catalog snapshot (hot reload at Turn boundaries).
func (s *Service) RefreshSkills(list []skill.Skill) {
	s.mu.Lock()
	s.Skills = list
	s.mu.Unlock()
}

func (s *Service) disabledSkillSet() map[string]bool {
	out := map[string]bool{}
	if s.Cfg == nil {
		return out
	}
	for _, name := range s.Cfg.Read().Skills.Disabled {
		if name != "" {
			out[name] = true
		}
	}
	return out
}

func (s *Service) SkillList(scope string) []map[string]any {
	disabled := s.disabledSkillSet()
	s.mu.Lock()
	skills := append([]skill.Skill(nil), s.Skills...)
	s.mu.Unlock()
	out := make([]map[string]any, 0, len(skills))
	for _, sk := range skills {
		if scope != "" && sk.Scope != scope {
			continue
		}
		out = append(out, map[string]any{
			"name":                     sk.Name,
			"scope":                    sk.Scope,
			"path":                     sk.Path,
			"description":              sk.Description,
			"enabled":                  !disabled[sk.Name],
			"disable_model_invocation": sk.DisableModelInvocation,
			"allowed_tools":            sk.AllowedTools,
			"license":                  sk.License,
			"compatibility":            sk.Compatibility,
			"broken":                   sk.Broken,
			"warnings":                 sk.Warnings,
		})
	}
	return out
}

func (s *Service) SkillRead(name string) (string, error) {
	s.mu.Lock()
	skills := append([]skill.Skill(nil), s.Skills...)
	s.mu.Unlock()
	for _, sk := range skills {
		if sk.Name == name {
			b, err := os.ReadFile(filepath.Join(sk.Path, "SKILL.md"))
			if err != nil {
				return "", err
			}
			if len(b) > 64*1024 {
				b = b[:64*1024]
			}
			return string(b), nil
		}
	}
	return "", errx.NotFound("skill not found: " + name)
}

func (s *Service) skillRootForScope(scope string) (string, error) {
	switch scope {
	case "", "global":
		if s.Home == "" {
			return "", errx.InvalidConfig("home skill directory unavailable")
		}
		return filepath.Join(s.Home, "skills"), nil
	case "project":
		if !s.Trusted {
			return "", errx.InvalidConfig("cannot modify project skills in untrusted workspace")
		}
		if s.ProjectRoot == "" {
			return "", errx.InvalidConfig("project root unavailable")
		}
		return filepath.Join(s.ProjectRoot, ".nekomata", "skills"), nil
	default:
		return "", errx.InvalidConfig("scope must be global or project")
	}
}

func (s *Service) SkillSave(name, scope string, cfgMap map[string]any) error {
	if !skill.ValidName(name) {
		return errx.InvalidConfig("skill name must match [a-z0-9-] (1-64 chars, no leading/double hyphen)")
	}
	if scope == "" {
		scope = "global"
	}
	rootDir, err := s.skillRootForScope(scope)
	if err != nil {
		return err
	}
	desc, _ := cfgMap["description"].(string)
	body, _ := cfgMap["body"].(string)
	disableModel, _ := cfgMap["disable_model_invocation"].(bool)
	lic, _ := cfgMap["license"].(string)
	compat, _ := cfgMap["compatibility"].(string)
	var allowed []string
	if raw, ok := cfgMap["allowed_tools"].([]any); ok {
		for _, v := range raw {
			if str, ok := v.(string); ok && strings.TrimSpace(str) != "" {
				allowed = append(allowed, strings.TrimSpace(str))
			}
		}
	} else if rawStr, ok := cfgMap["allowed_tools"].([]string); ok {
		allowed = rawStr
	}
	if _, err := skill.SaveSkill(rootDir, name, skill.SaveOptions{
		Description:            desc,
		Body:                   body,
		DisableModelInvocation: disableModel,
		AllowedTools:           allowed,
		License:                lic,
		Compatibility:          compat,
		Scope:                  scope,
	}); err != nil {
		return errx.InvalidConfig(err.Error())
	}
	_, err = s.SkillReload()
	return err
}

func (s *Service) SkillDelete(name, scope string) error {
	if !skill.ValidName(name) {
		return errx.InvalidConfig("invalid skill name")
	}
	if scope == "" {
		scope = "global"
	}
	rootDir, err := s.skillRootForScope(scope)
	if err != nil {
		return err
	}
	if err := skill.DeleteSkill(rootDir, name); err != nil {
		if strings.Contains(err.Error(), "not found") {
			return errx.NotFound(err.Error())
		}
		return errx.InvalidConfig(err.Error())
	}
	_, err = s.SkillReload()
	return err
}

func (s *Service) SkillSetEnabled(name string, enabled bool) (int64, error) {
	if s.Cfg == nil {
		return 0, errx.InvalidConfig("config service unavailable")
	}
	if name == "" {
		return 0, errx.InvalidConfig("skill name required")
	}
	path := s.Cfg.GlobalPath()
	if path == "" {
		return 0, errx.InvalidConfig("global config path unavailable")
	}
	cur := s.Cfg.Read().Skills.Disabled
	var next []string
	found := false
	for _, d := range cur {
		if d == name {
			found = true
			if enabled {
				continue
			}
		}
		next = append(next, d)
	}
	if !enabled && !found {
		next = append(next, name)
	}
	if next == nil {
		next = []string{}
	}
	if err := config.WritePatch(path, map[string]any{
		"skills": map[string]any{"disabled": next},
	}); err != nil {
		return 0, err
	}
	if err := s.Cfg.Reload(); err != nil {
		return 0, err
	}
	_, _ = s.SkillReload()
	return s.Cfg.Version(), nil
}

func (s *Service) SkillReload() ([]map[string]any, error) {
	var roots []skill.Root
	if s.Home != "" {
		roots = append(roots, skill.Root{Scope: "global", Dir: filepath.Join(s.Home, "skills")})
		roots = append(roots, skill.Root{Scope: "global", Dir: filepath.Join(s.Home, ".agents", "skills")})
	}
	if s.Trusted && s.ProjectRoot != "" {
		roots = append(roots, skill.Root{Scope: "project", Dir: filepath.Join(s.ProjectRoot, ".nekomata", "skills")})
		roots = append(roots, skill.Root{Scope: "project", Dir: filepath.Join(s.ProjectRoot, "skills")})
		roots = append(roots, skill.Root{Scope: "project", Dir: filepath.Join(s.ProjectRoot, ".agents", "skills")})
		if s.Cfg != nil {
			for _, er := range s.Cfg.Read().Skills.ExtraRoots {
				if !filepath.IsAbs(er) {
					er = filepath.Join(s.ProjectRoot, er)
				}
				roots = append(roots, skill.Root{Scope: "extra", Dir: er})
			}
		}
	}
	if len(roots) > 0 {
		discovered := skill.Discover(roots)
		s.RefreshSkills(discovered)
		disabled := s.disabledSkillSet()
		var entries []ctxeng.SkillEntry
		for _, sk := range discovered {
			if !sk.Broken && !disabled[sk.Name] && !sk.DisableModelInvocation {
				entries = append(entries, ctxeng.SkillEntry{
					Name: sk.Name, Description: sk.Description, Path: sk.Path,
				})
			}
		}
		if s.R != nil {
			var dirs []string
			for _, r := range roots {
				dirs = append(dirs, r.Dir)
			}
			s.R.SkillRoots = dirs
			if s.R.eng != nil {
				s.R.eng.SetSkills(entries)
			}
		}
	}
	return s.SkillList(""), nil
}

func (s *Service) HookList() []map[string]any {
	out := make([]map[string]any, 0, len(s.HooksCfg))
	for _, h := range s.HooksCfg {
		out = append(out, map[string]any{
			"name": h.Name, "event": h.Event, "type": h.Type, "command": h.Command,
			"url": h.URL, "builtin": h.Builtin, "timeout": h.Timeout,
			"on_error": h.OnError, "enabled": h.Enabled, "scope": h.Scope,
			"matcher": map[string]any{"tool": h.Matcher.Tool, "path": h.Matcher.Path, "mcp_server": h.Matcher.MCPServer},
		})
	}
	return out
}

func (s *Service) HookTest(event string, payload map[string]any) (map[string]any, error) {
	if s.Hooks == nil {
		return nil, errx.InvalidConfig("hook engine unavailable")
	}
	reps, updated, dec := s.Hooks.Run(context.Background(), event, payload)
	rs := make([]map[string]any, 0, len(reps))
	for _, r := range reps {
		rs = append(rs, map[string]any{
			"hook": r.Hook, "event": r.Event, "exit_code": r.ExitCode,
			"latency_ms": r.LatencyMs, "decision": r.Decision.Decision,
		})
	}
	return map[string]any{
		"decision": dec.Decision, "reason": dec.Reason,
		"additional_context": dec.AdditionalContext, "updated_input": updated,
		"runs": rs,
	}, nil
}
