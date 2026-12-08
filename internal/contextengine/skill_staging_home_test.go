package contextengine

import (
	"os"
	"testing"
)

func TestCapturedHomeStagingDistinguishesPresentEmptyAbsentAndNonEmpty(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	lib := NewLibrary(dir + "/library")
	name := "private-captured-home-fixture"
	stageFixtureWrite(t, dir+"/.claude/skills/"+name+"/SKILL.md", "RELATIVE HOME")
	ambient := t.TempDir()
	stageFixtureWrite(t, ambient+"/.claude/skills/"+name+"/SKILL.md", "AMBIENT MUST NOT LEAK")
	t.Setenv("HOME", ambient)
	empty := ""
	s := StageSkillPackagesAtWithHome(lib, []string{name}, dir+"/present-empty", &empty)
	if s == nil {
		t.Fatal("present-empty HOME lost relative operator skill")
	}
	b, e := os.ReadFile(s.Root + "/skills/" + name + "/SKILL.md")
	if e != nil || string(b) != "RELATIVE HOME" {
		t.Fatal(e, string(b))
	}
	if StageSkillPackagesAtWithHome(lib, []string{name}, dir+"/absent", nil) != nil {
		t.Fatal("absent HOME read relative or ambient profile")
	}
	if StageSkillPackagesAt(lib, []string{name}, dir+"/compatibility", "") != nil {
		t.Fatal("string wrapper changed empty interpretation")
	}
	home := t.TempDir()
	stageFixtureWrite(t, home+"/.claude/skills/"+name+"/SKILL.md", "CAPTURED HOME")
	s = StageSkillPackagesAtWithHome(lib, []string{name}, dir+"/non-empty", &home)
	if s == nil {
		t.Fatal("non-empty HOME")
	}
	b, e = os.ReadFile(s.Root + "/skills/" + name + "/SKILL.md")
	if e != nil || string(b) != "CAPTURED HOME" {
		t.Fatal(e, string(b))
	}
	stageFixtureWrite(t, lib.Root+"/skills/"+name+"/SKILL.md", "LIBRARY FIRST")
	s = StageSkillPackagesAtWithHome(lib, []string{name}, dir+"/library-first", &empty)
	b, e = os.ReadFile(s.Root + "/skills/" + name + "/SKILL.md")
	if e != nil || string(b) != "LIBRARY FIRST" {
		t.Fatal(e, string(b))
	}
}
