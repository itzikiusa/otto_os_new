package review

import (
	"os"
	"otto/internal/contextengine"
	"testing"
)

func capturedLensWrite(t *testing.T, p, b string) {
	t.Helper()
	if e := os.MkdirAll(p, 0755); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p+"/SKILL.md", []byte(b), 0644); e != nil {
		t.Fatal(e)
	}
}
func TestCapturedHomeInlineResolverDistinguishesPresentEmptyAbsentAndNonEmpty(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	lib := contextengine.NewLibrary(dir + "/library")
	name := "private-captured-home-fixture"
	capturedLensWrite(t, dir+"/.claude/skills/"+name, "RELATIVE HOME")
	ambient := t.TempDir()
	capturedLensWrite(t, ambient+"/.claude/skills/"+name, "AMBIENT MUST NOT LEAK")
	t.Setenv("HOME", ambient)
	empty := ""
	if got := ResolveSkillInlineWithHome(lib, name, &empty); got != "RELATIVE HOME" {
		t.Fatal(got)
	}
	if got := ResolveSkillInlineWithHome(lib, name, nil); got != "" {
		t.Fatal("absent read profile", got)
	}
	if got := ResolveSkillInline(lib, name, ""); got != "" {
		t.Fatal("compatibility wrapper changed", got)
	}
	home := t.TempDir()
	capturedLensWrite(t, home+"/.claude/skills/"+name, "CAPTURED HOME")
	if got := ResolveSkillInlineWithHome(lib, name, &home); got != "CAPTURED HOME" {
		t.Fatal(got)
	}
	if e := lib.PutSkill(name, "LIBRARY FIRST"); e != nil {
		t.Fatal(e)
	}
	if got := ResolveSkillInlineWithHome(lib, name, &empty); got != ResolveSkillInline(lib, name, home) {
		t.Fatal("library order changed", got)
	}
	for _, bad := range []string{"../private-captured-home-fixture", "unsafe/name", "bad\\name", ".."} {
		if got := ResolveSkillInlineWithHome(lib, bad, &empty); got != "" {
			t.Fatal(bad, got)
		}
	}
	if got := ResolveSkillInlineWithHome(lib, "skills-reviewer", nil); got == "" {
		t.Fatal("bundled fallback lost")
	}
}
