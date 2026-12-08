package vaultdocs

import (
	"os"
	"otto/internal/contextengine"
	"testing"
)

func TestCapturedHomeVaultFallbackPreservesPresenceWithoutAmbientProfile(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	lib := contextengine.NewLibrary(dir + "/library")
	name := "private-captured-home-fixture"
	if e := os.MkdirAll(dir+"/.claude/skills/"+name, 0755); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(dir+"/.claude/skills/"+name+"/SKILL.md", []byte("RELATIVE HOME"), 0644); e != nil {
		t.Fatal(e)
	}
	empty := ""
	present := SkillFallbacksWithHome(lib, []string{name}, &empty)
	if present[name] != "RELATIVE HOME" {
		t.Fatal(present)
	}
	if got := SkillFallbacksWithHome(lib, []string{name}, nil); len(got) != 0 {
		t.Fatal(got)
	}
	if got := SkillFallbacks(lib, []string{name}, ""); len(got) != 0 {
		t.Fatal("compatibility wrapper changed", got)
	}
}
