package contextengine

import (
	"os"
	"otto/internal/transcript"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func stageFixtureWrite(t *testing.T, p, s string) {
	t.Helper()
	d := transcript.ParentPath(p)
	if d != nil {
		if e := os.MkdirAll(*d, 0777); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.WriteFile(p, []byte(s), 0666); e != nil {
		t.Fatal(e)
	}
}
func TestSourceBundledFallbackMaterializesNativeAndNeutralViews(t *testing.T) {
	tmp := t.TempDir()
	lib := NewLibrary(tmp + "/library")
	bundle := tmp + "/bundle"
	s := StageSkillPackagesAt(lib, []string{"skills-reviewer"}, bundle, tmp+"/home")
	if s == nil || s.Root != bundle {
		t.Fatal(s)
	}
	for _, p := range []string{"SKILL.md", "references/review-rubric.md"} {
		found := false
		for _, v := range s.Files["skills-reviewer"] {
			if v == p {
				found = true
			}
		}
		if !found {
			t.Fatal(p, s.Files)
		}
	}
	for _, root := range []string{bundle + "/skills", bundle + "/.claude/skills"} {
		for _, p := range []string{"SKILL.md", "references/review-rubric.md", "scripts/skill_review.py"} {
			if i, e := os.Stat(root + "/skills-reviewer/" + p); e != nil || !i.Mode().IsRegular() {
				t.Fatal(p, e)
			}
		}
	}
}
func TestSourceLibraryPackageTakesPrecedenceOverBundledFallback(t *testing.T) {
	tmp := t.TempDir()
	lib := NewLibrary(tmp + "/library")
	p := tmp + "/library/skills/skills-reviewer"
	stageFixtureWrite(t, p+"/SKILL.md", "LIBRARY COPY")
	stageFixtureWrite(t, p+"/references/local.md", "local")
	bundle := tmp + "/bundle"
	s := StageSkillPackagesAt(lib, []string{"skills-reviewer"}, bundle, tmp+"/home")
	if s == nil {
		t.Fatal("not staged")
	}
	b, e := os.ReadFile(bundle + "/skills/skills-reviewer/SKILL.md")
	if e != nil || string(b) != "LIBRARY COPY" {
		t.Fatal(string(b), e)
	}
	if !reflect.DeepEqual(s.Files["skills-reviewer"], []string{"SKILL.md", "references/local.md"}) {
		t.Fatal(s.Files)
	}
}
func TestSourcePartialStagingReportsEachSuccessfulPackage(t *testing.T) {
	tmp := t.TempDir()
	lib := NewLibrary(tmp + "/library")
	broken := tmp + "/library/skills/broken-skill"
	stageFixtureWrite(t, broken+"/SKILL.md", "BROKEN FALLBACK BODY")
	if e := os.Symlink(broken+"/missing", broken+"/dangling"); e != nil {
		t.Fatal(e)
	}
	bundle := tmp + "/bundle"
	s := StageSkillPackagesAt(lib, []string{"skills-reviewer", "broken-skill"}, bundle, tmp+"/home")
	if s == nil {
		t.Fatal("not staged")
	}
	if _, ok := s.Files["skills-reviewer"]; !ok {
		t.Fatal(s.Files)
	}
	if _, ok := s.Files["broken-skill"]; ok {
		t.Fatal(s.Files)
	}
	for _, p := range []string{"skills/broken-skill", ".claude/skills/broken-skill"} {
		if _, e := os.Lstat(bundle + "/" + p); !os.IsNotExist(e) {
			t.Fatal(p, e)
		}
	}
}
func TestSourceUnsafeNamesNeverEscapeOrRemoveOutsideBundle(t *testing.T) {
	tmp := t.TempDir()
	lib := NewLibrary(tmp + "/library")
	bundle := tmp + "/bundle"
	outside := tmp + "/outside"
	stageFixtureWrite(t, outside+"/keep.txt", "keep")
	s := StageSkillPackagesAt(lib, []string{outside, "../outside", "safe/../../outside"}, bundle, tmp+"/home")
	if s != nil {
		t.Fatal(s)
	}
	b, e := os.ReadFile(outside + "/keep.txt")
	if e != nil || string(b) != "keep" {
		t.Fatal(string(b), e)
	}
}
func TestAdditionalStagingRefreshesViewsSkipsHeavyDirsAndPreservesModes(t *testing.T) {
	tmp := t.TempDir()
	lib := NewLibrary(tmp + "/library")
	p := tmp + "/library/skills/custom"
	for _, f := range []string{"SKILL.md", "z.md", "a.md", "nested/a.md", ".git/no", "node_modules/no", "nested/target/no"} {
		stageFixtureWrite(t, p+"/"+f, f)
	}
	stageFixtureWrite(t, p+"/run.sh", "execute")
	if e := os.Chmod(p+"/run.sh", 0751); e != nil {
		t.Fatal(e)
	}
	bundle := tmp + "/bundle"
	stageFixtureWrite(t, bundle+"/skills/custom/stale", "stale")
	stageFixtureWrite(t, bundle+"/.claude/skills/custom/stale", "stale")
	s := StageSkillPackagesAt(lib, []string{"custom", "custom"}, bundle, tmp+"/home")
	want := []string{"SKILL.md", "a.md", "nested/a.md", "run.sh", "z.md"}
	if s == nil || !reflect.DeepEqual(s.Files["custom"], want) {
		t.Fatal(s)
	}
	for _, root := range []string{"skills", ".claude/skills"} {
		base := bundle + "/" + root + "/custom"
		for _, bad := range []string{"stale", ".git", "node_modules", "nested/target"} {
			if _, e := os.Stat(base + "/" + bad); !os.IsNotExist(e) {
				t.Fatal(bad, e)
			}
		}
		i, e := os.Stat(base + "/run.sh")
		if e != nil || i.Mode().Perm() != 0751 {
			t.Fatal(i, e)
		}
	}
	if !sort.StringsAreSorted(s.Files["custom"]) {
		t.Fatal(s.Files)
	}
}
func TestAdditionalStagingCapturedHomeAndDestinationSymlink(t *testing.T) {
	tmp := t.TempDir()
	home := tmp + "/captured"
	lib := NewLibrary(tmp + "/library")
	stageFixtureWrite(t, home+"/.claude/skills/custom/SKILL.md", "HOME")
	outside := tmp + "/outside"
	stageFixtureWrite(t, outside+"/keep", "KEEP")
	bundle := tmp + "/bundle"
	if e := os.MkdirAll(bundle+"/skills", 0777); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(outside, bundle+"/skills/custom"); e != nil {
		t.Fatal(e)
	}
	s := StageSkillPackagesAt(lib, []string{"custom"}, bundle, home)
	if s == nil {
		t.Fatal("home fallback")
	}
	b, e := os.ReadFile(outside + "/keep")
	if e != nil || string(b) != "KEEP" {
		t.Fatal(e, string(b))
	}
	b, e = os.ReadFile(bundle + "/skills/custom/SKILL.md")
	if e != nil || string(b) != "HOME" {
		t.Fatal(e, string(b))
	}
	if StageSkillPackagesAt(lib, []string{"not-a-real-bundled-skill"}, tmp+"/none", "") != nil {
		t.Fatal("unknown staged")
	}
}
func TestAdditionalStagingRawSymlinkParentRoots(t *testing.T) {
	tmp := t.TempDir()
	if e := os.MkdirAll(tmp+"/actual/child", 0777); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(tmp+"/actual/child", tmp+"/alias"); e != nil {
		t.Fatal(e)
	}
	raw := tmp + "/alias/../library"
	lib := NewLibrary(raw)
	stageFixtureWrite(t, tmp+"/actual/library/skills/raw/SKILL.md", "RAW")
	s := StageSkillPackagesAt(lib, []string{"raw"}, tmp+"/bundle", "")
	if s == nil {
		t.Fatal("cleaned raw library path")
	}
	if !strings.Contains(s.Root, "bundle") {
		t.Fatal(s)
	}
}
