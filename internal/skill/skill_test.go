package skill

import (
	"os"
	"path/filepath"
	"testing"
)

func writeSkill(t *testing.T, dir, name, fm string) {
	t.Helper()
	_ = os.MkdirAll(filepath.Join(dir, name), 0755)
	content := "---\n" + fm + "\n---\nbody\n"
	if err := os.WriteFile(filepath.Join(dir, name, "SKILL.md"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverOverride(t *testing.T) {
	base := t.TempDir()
	g, p := filepath.Join(base, "g"), filepath.Join(base, "p")
	_ = os.MkdirAll(g, 0755)
	_ = os.MkdirAll(p, 0755)
	writeSkill(t, g, "pdf", "name: pdf\ndescription: global one")
	writeSkill(t, p, "pdf", "name: pdf\ndescription: project one")
	got := Discover([]Root{{Scope: "global", Dir: g}, {Scope: "project", Dir: p}})
	if len(got) != 1 || got[0].Description != "project one" {
		t.Fatalf("project should override: %+v", got)
	}
}

func TestBrokenAndLint(t *testing.T) {
	base := t.TempDir()
	_ = os.MkdirAll(base, 0755)
	writeSkill(t, base, "bad", "name: other")
	got := Discover([]Root{{Scope: "global", Dir: base}})
	if len(got) != 1 || !got[0].Broken && len(got[0].Warnings) == 0 {
		// name mismatch warns (not broken), missing description warns
		if len(got[0].Warnings) == 0 {
			t.Fatalf("expected warnings: %+v", got[0])
		}
	}
}

func TestCatalogDropOrder(t *testing.T) {
	in := []Skill{
		{Name: "b", Scope: "builtin"}, {Name: "g", Scope: "global"}, {Name: "p", Scope: "project"},
	}
	kept := Catalog(in, 1)
	if len(kept) != 1 || kept[0].Scope != "project" {
		t.Fatalf("project kept last: %+v", kept)
	}
}

func TestIsSkillPath(t *testing.T) {
	base := t.TempDir()
	roots := []Root{{Scope: "project", Dir: base}}
	name, ok := IsSkillPath(filepath.Join(base, "pdf", "SKILL.md"), roots)
	if !ok || name != "pdf" {
		t.Fatalf("got %s %v", name, ok)
	}
	if _, ok := IsSkillPath(filepath.Join(base, "..", "evil"), roots); ok {
		t.Fatal("escape should fail")
	}
}

func TestSaveDeleteAndSpecFields(t *testing.T) {
	base := t.TempDir()
	sk, err := SaveSkill(base, "code-review", SaveOptions{
		Description:            "Review pull requests carefully",
		Body:                   "# Steps\n1. Check diff\n",
		DisableModelInvocation: true,
		AllowedTools:           []string{"read", "grep"},
		License:                "MIT",
		Scope:                  "global",
	})
	if err != nil {
		t.Fatalf("SaveSkill: %v", err)
	}
	if sk.Broken || len(sk.Warnings) > 0 {
		t.Fatalf("unexpected broken/warnings: %+v", sk)
	}
	if !sk.DisableModelInvocation || len(sk.AllowedTools) != 2 || sk.License != "MIT" {
		t.Fatalf("spec fields mismatch: %+v", sk)
	}
	if _, err := SaveSkill(base, "../bad", SaveOptions{Description: "x"}); err == nil {
		t.Fatal("expected invalid name error")
	}
	if err := DeleteSkill(base, "code-review"); err != nil {
		t.Fatalf("DeleteSkill: %v", err)
	}
	if got := Discover([]Root{{Scope: "global", Dir: base}}); len(got) != 0 {
		t.Fatalf("expected deleted, got %+v", got)
	}
}
