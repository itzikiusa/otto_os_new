package contextengine

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func userSkillSource(t *testing.T, root string) string {
	t.Helper()
	p := filepath.Join(root, "src", "grill")
	if e := os.MkdirAll(filepath.Join(p, "references"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(p, "SKILL.md"), []byte("---\nversion: 2\n---\n# grill\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(p, "references", "notes.md"), []byte("notes\n"), 0600); e != nil {
		t.Fatal(e)
	}
	return p
}
func mustWriteUser(t *testing.T, p, s string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, []byte(s), 0600); e != nil {
		t.Fatal(e)
	}
}
func TestSourceFailedNewInstallDoesNotLeaveUnownedPartialTree(t *testing.T) {
	r := t.TempDir()
	src := userSkillSource(t, r)
	p := filepath.Join(r, "provider")
	os.MkdirAll(filepath.Join(p, ".otto-managed.json"), 0700)
	if _, e := InstallUserSkillsIntoDirs([]string{p}, "grill", src); e == nil {
		t.Fatal("expectederror")
	}
	if _, e := os.Stat(filepath.Join(p, "grill")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	os.Remove(filepath.Join(p, ".otto-managed.json"))
	owned, e := InstallUserSkillsIntoDirs([]string{p}, "grill", src)
	if e != nil || len(owned) != 0 {
		t.Fatal(owned, e)
	}
	if st, e := os.Stat(filepath.Join(p, "grill/SKILL.md")); e != nil || !st.Mode().IsRegular() {
		t.Fatal(st, e)
	}
	if !reflect.DeepEqual(ReadManifest(p), []string{"grill"}) {
		t.Fatal(ReadManifest(p))
	}
}
func TestSourceFailureAnotherProviderPreservesUserOwnedContent(t *testing.T) {
	r := t.TempDir()
	src := userSkillSource(t, r)
	mine, broken := filepath.Join(r, "mine"), filepath.Join(r, "broken")
	mustWriteUser(t, filepath.Join(mine, "grill/SKILL.md"), "user-authored")
	os.MkdirAll(filepath.Join(broken, ".otto-managed.json"), 0700)
	if _, e := InstallUserSkillsIntoDirs([]string{mine, broken}, "grill", src); e == nil {
		t.Fatal("expectederror")
	}
	b, e := os.ReadFile(filepath.Join(mine, "grill/SKILL.md"))
	if e != nil || string(b) != "user-authored" {
		t.Fatal(string(b), e)
	}
	if _, e := os.Stat(filepath.Join(broken, "grill")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if len(ReadManifest(mine)) != 0 {
		t.Fatal("claimed")
	}
}
func TestSourceMalformedManifestRefusesInsteadOfDisowning(t *testing.T) {
	r := t.TempDir()
	src := userSkillSource(t, r)
	d := filepath.Join(r, "claude")
	if _, e := InstallUserSkillsIntoDirs([]string{d}, "grill", src); e != nil {
		t.Fatal(e)
	}
	other := filepath.Join(r, "src/other")
	mustWriteUser(t, filepath.Join(other, "SKILL.md"), "# other\n")
	bad := "{\"skills\": [\"gri"
	mustWriteUser(t, filepath.Join(d, ".otto-managed.json"), bad)
	_, e := InstallUserSkillsIntoDirs([]string{d}, "grill", src)
	if !errors.Is(e, ErrInvalidData) {
		t.Fatal(e)
	}
	if _, e := InstallUserSkillsIntoDirs([]string{d}, "other", other); e == nil {
		t.Fatal("expectederror")
	}
	if _, e := os.Stat(filepath.Join(d, "other")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if e := UninstallUserSkillsFromDirs([]string{d}, "grill"); e == nil {
		t.Fatal("expectederror")
	}
	if st, e := os.Stat(filepath.Join(d, "grill/SKILL.md")); e != nil || !st.Mode().IsRegular() {
		t.Fatal(st, e)
	}
	b, e := os.ReadFile(filepath.Join(d, ".otto-managed.json"))
	if e != nil || string(b) != bad {
		t.Fatal(string(b), e)
	}
}
func TestSourceInstallCopiesFullTreeAndRecordsManifest(t *testing.T) {
	r := t.TempDir()
	src := userSkillSource(t, r)
	dirs := []string{filepath.Join(r, "claude/skills"), filepath.Join(r, "codex/skills")}
	if _, e := InstallUserSkillsIntoDirs(dirs, "grill", src); e != nil {
		t.Fatal(e)
	}
	for _, d := range dirs {
		for _, p := range []string{"SKILL.md", "references/notes.md"} {
			if st, e := os.Stat(filepath.Join(d, "grill", p)); e != nil || !st.Mode().IsRegular() {
				t.Fatal(st, e)
			}
		}
		if !reflect.DeepEqual(ReadManifest(d), []string{"grill"}) {
			t.Fatal(ReadManifest(d))
		}
	}
}
func TestSourceUpdateCleanOverwritesAndManifestIdempotent(t *testing.T) {
	r := t.TempDir()
	src := userSkillSource(t, r)
	d := filepath.Join(r, "claude/skills")
	if _, e := InstallUserSkillsIntoDirs([]string{d}, "grill", src); e != nil {
		t.Fatal(e)
	}
	mustWriteUser(t, filepath.Join(d, "grill/STALE.md"), "x")
	if _, e := InstallUserSkillsIntoDirs([]string{d}, "grill", src); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(d, "grill/STALE.md")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if st, e := os.Stat(filepath.Join(d, "grill/SKILL.md")); e != nil || !st.Mode().IsRegular() {
		t.Fatal(st, e)
	}
	if !reflect.DeepEqual(ReadManifest(d), []string{"grill"}) {
		t.Fatal(ReadManifest(d))
	}
}
func TestSourceInstallNeverReplacesUnmanagedOrSymlinkProviderSkill(t *testing.T) {
	r := t.TempDir()
	src := userSkillSource(t, r)
	mine, linked, fresh, repo := filepath.Join(r, "claude/skills"), filepath.Join(r, "codex/skills"), filepath.Join(r, "gemini/skills"), filepath.Join(r, "ai_skills/grill")
	mustWriteUser(t, filepath.Join(mine, "grill/SKILL.md"), "my own grill\n")
	mustWriteUser(t, filepath.Join(repo, "SKILL.md"), "synced\n")
	os.MkdirAll(linked, 0700)
	if e := os.Symlink(repo, filepath.Join(linked, "grill")); e != nil {
		t.Fatal(e)
	}
	if e := WriteManifest(linked, []string{"grill"}); e != nil {
		t.Fatal(e)
	}
	skipped, e := InstallUserSkillsIntoDirs([]string{mine, linked, fresh}, "grill", src)
	if e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(filepath.Join(mine, "grill/SKILL.md"))
	if e != nil || string(b) != "my own grill\n" {
		t.Fatal(string(b), e)
	}
	if len(ReadManifest(mine)) != 0 {
		t.Fatal("claimed")
	}
	st, e := os.Lstat(filepath.Join(linked, "grill"))
	if e != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatal(st, e)
	}
	b, e = os.ReadFile(filepath.Join(repo, "SKILL.md"))
	if e != nil || string(b) != "synced\n" {
		t.Fatal(string(b), e)
	}
	contains := func(s string) bool {
		for _, x := range skipped {
			if x == s {
				return true
			}
		}
		return false
	}
	if !contains(linked) || !contains(mine) {
		t.Fatal(skipped)
	}
	if st, e := os.Stat(filepath.Join(fresh, "grill/references/notes.md")); e != nil || !st.Mode().IsRegular() {
		t.Fatal(st, e)
	}
	if contains(fresh) {
		t.Fatal(skipped)
	}
}
func TestSourceUninstallOnlyRemovesManagedSkills(t *testing.T) {
	r := t.TempDir()
	src := userSkillSource(t, r)
	d := filepath.Join(r, "claude/skills")
	if _, e := InstallUserSkillsIntoDirs([]string{d}, "grill", src); e != nil {
		t.Fatal(e)
	}
	mustWriteUser(t, filepath.Join(d, "mine/SKILL.md"), "mine\n")
	if e := UninstallUserSkillsFromDirs([]string{d}, "grill"); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(d, "grill")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if len(ReadManifest(d)) != 0 {
		t.Fatal(ReadManifest(d))
	}
	if st, e := os.Stat(filepath.Join(d, "mine/SKILL.md")); e != nil || !st.Mode().IsRegular() {
		t.Fatal(st, e)
	}
	if e := UninstallUserSkillsFromDirs([]string{d}, "mine"); e != nil {
		t.Fatal(e)
	}
	if st, e := os.Stat(filepath.Join(d, "mine/SKILL.md")); e != nil || !st.Mode().IsRegular() {
		t.Fatal(st, e)
	}
}
