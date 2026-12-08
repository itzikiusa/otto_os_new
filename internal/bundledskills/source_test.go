package bundledskills

import (
	"fmt"
	"os"
	"otto/internal/contextengine"
	"otto/internal/skills"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, []byte(s), 0600); e != nil {
		t.Fatal(e)
	}
}
func first(t *testing.T) skills.BundledSkill {
	t.Helper()
	a := skills.ListBundled()
	if len(a) == 0 {
		t.Fatal("a bundled skill")
	}
	return a[0]
}
func contains(a []string, s string) bool {
	for _, x := range a {
		if x == s {
			return true
		}
	}
	return false
}
func TestSourceInstallCommitMessageSkillRoundTrip(t *testing.T) {
	r := t.TempDir()
	lib := contextengine.NewLibrary(r)
	if ok, e := InstallInto(lib, "commit-message"); e != nil || !ok {
		t.Fatal(ok, e)
	}
	for _, p := range []string{"skills/commit-message/SKILL.md", "skills/commit-message/references/commit-conventions.md", "skills/commit-message/scripts/prepare-commit-context.sh"} {
		if _, e := os.Stat(filepath.Join(r, p)); e != nil {
			t.Fatal(e)
		}
	}
	st, e := os.Stat(filepath.Join(r, "skills/commit-message/scripts/prepare-commit-context.sh"))
	if e != nil || st.Mode()&0111 == 0 {
		t.Fatal(st, e)
	}
}
func TestSourceInstallAndStateRoundTrip(t *testing.T) {
	r := t.TempDir()
	lib := contextengine.NewLibrary(r)
	if s := State(lib, "grill"); s == nil || s.Kind != "not_installed" {
		t.Fatal(s)
	}
	if ok, e := InstallInto(lib, "grill"); e != nil || !ok {
		t.Fatal(ok, e)
	}
	if _, e := os.Stat(filepath.Join(r, "skills/grill/SKILL.md")); e != nil {
		t.Fatal(e)
	}
	st, e := os.Stat(filepath.Join(r, "skills/grill/scripts/scope-change.sh"))
	if e != nil || st.Mode()&0111 == 0 {
		t.Fatal(st, e)
	}
	if s := State(lib, "grill"); s == nil || s.Kind != "up_to_date" {
		t.Fatal(s)
	}
	if ok, e := InstallInto(lib, "not-a-skill"); e != nil || ok {
		t.Fatal(ok, e)
	}
}
func TestSourceConsecutiveBackupsNeverReuseSameDirectory(t *testing.T) {
	r := t.TempDir()
	a, e := backupDir(r, "grill")
	if e != nil {
		t.Fatal(e)
	}
	b, e := backupDir(r, "grill")
	if e != nil {
		t.Fatal(e)
	}
	if a == b {
		t.Fatal("laterinstalloverwritesearliersafetycopy")
	}
	write(t, filepath.Join(a, "SKILL.md"), "original")
	write(t, filepath.Join(b, "SKILL.md"), "edited")
	v, e := os.ReadFile(filepath.Join(a, "SKILL.md"))
	if e != nil || string(v) != "original" {
		t.Fatal(string(v), e)
	}
	pruneBackups(r, "grill", 1)
	a2, e := os.ReadDir(filepath.Join(r, "skills-backup"))
	if e != nil || len(a2) != 1 {
		t.Fatal(a2, e)
	}
}
func TestSourcePruneBackupsKeepsNewestNForSkillOnly(t *testing.T) {
	r := t.TempDir()
	b := filepath.Join(r, "skills-backup")
	for _, d := range []string{"grill-1", "grill-5", "grill-3", "grill-9", "grill-x-2", "other-1"} {
		if e := os.MkdirAll(filepath.Join(b, d), 0700); e != nil {
			t.Fatal(e)
		}
	}
	pruneBackups(r, "grill", 2)
	dirs, e := os.ReadDir(b)
	if e != nil {
		t.Fatal(e)
	}
	a := []string{}
	for _, v := range dirs {
		a = append(a, v.Name())
	}
	if !reflect.DeepEqual(a, []string{"grill-5", "grill-9", "grill-x-2", "other-1"}) {
		t.Fatal(a)
	}
}
func TestSourceBulkRetryRepairsProviderMirrorsAfterLibraryInstalled(t *testing.T) {
	r := t.TempDir()
	lib := contextengine.NewLibrary(filepath.Join(r, "library"))
	b := first(t)
	blocked := filepath.Join(r, "blocked")
	write(t, blocked, "not a directory")
	providers := []string{filepath.Join(r, "provider-a"), filepath.Join(blocked, "skills")}
	s, e := New(lib, providers)
	if e != nil {
		t.Fatal(e)
	}
	a := s.InstallAll(&b.Category, true, false)
	found := false
	for _, f := range a.Failed {
		found = found || f.Name == b.Name
	}
	if !found {
		t.Fatal(a)
	}
	if st := State(lib, b.Name); st == nil || st.Kind != "up_to_date" {
		t.Fatal(st)
	}
	if e := os.Remove(blocked); e != nil {
		t.Fatal(e)
	}
	a = s.InstallAll(&b.Category, true, false)
	if len(a.Failed) > 0 {
		t.Fatal(a.Failed)
	}
	for _, p := range providers {
		v, e := os.ReadFile(filepath.Join(p, b.Name, "SKILL.md"))
		if e != nil {
			t.Fatal(e)
		}
		want, e := os.ReadFile(filepath.Join(lib.Root, "skills", b.Name, "SKILL.md"))
		if e != nil || string(v) != string(want) {
			t.Fatal(e)
		}
		v, e = os.ReadFile(filepath.Join(p, ".otto-managed.json"))
		if e != nil || !strings.Contains(string(v), b.Name) {
			t.Fatal(string(v), e)
		}
	}
	if _, e := os.Stat(filepath.Join(lib.Root, "skills-backup")); !os.IsNotExist(e) {
		t.Fatal("retryrewrotecurrentlibrary", e)
	}
}
func TestSourceBulkReconciliationPreservesAheadAndUserOwnedSkills(t *testing.T) {
	r := t.TempDir()
	lib := contextengine.NewLibrary(filepath.Join(r, "library"))
	b := first(t)
	installed := filepath.Join(lib.Root, "skills", b.Name)
	ahead := fmt.Sprintf("---\nversion: %d\n---\nlocal edits", b.Version+1)
	write(t, filepath.Join(installed, "SKILL.md"), ahead)
	p := filepath.Join(r, "provider")
	s, e := New(lib, []string{p})
	if e != nil {
		t.Fatal(e)
	}
	a := s.InstallAll(&b.Category, true, false)
	if !contains(a.Skipped, b.Name) {
		t.Fatal(a)
	}
	v, e := os.ReadFile(filepath.Join(installed, "SKILL.md"))
	if e != nil || string(v) != ahead {
		t.Fatal(string(v), e)
	}
	if _, e := os.Stat(filepath.Join(p, b.Name)); !os.IsNotExist(e) {
		t.Fatal("aheadcopiesmustremainoptin", e)
	}
	if ok, e := InstallInto(lib, b.Name); e != nil || !ok {
		t.Fatal(ok, e)
	}
	write(t, filepath.Join(p, b.Name, "SKILL.md"), "user copy")
	a = s.InstallAll(&b.Category, true, false)
	if len(a.Failed) > 0 {
		t.Fatal(a)
	}
	if !contains(a.UserOwned, filepath.Join(p, b.Name)) {
		t.Fatal(a)
	}
	v, e = os.ReadFile(filepath.Join(p, b.Name, "SKILL.md"))
	if e != nil || string(v) != "user copy" {
		t.Fatal(string(v), e)
	}
}
func TestSourceInstallManySkipsUpToDateSkills(t *testing.T) {
	r := t.TempDir()
	lib := contextengine.NewLibrary(r)
	b := first(t)
	for _, s := range skills.ListBundled() {
		if s.Category == b.Category {
			if ok, e := InstallInto(lib, s.Name); e != nil || !ok {
				t.Fatal(ok, e)
			}
		}
	}
	s, e := New(lib, []string{filepath.Join(r, "provider")})
	if e != nil {
		t.Fatal(e)
	}
	a := s.InstallAll(&b.Category, true, false)
	if !contains(a.Skipped, b.Name) {
		t.Fatal(a)
	}
	if len(a.Installed) != 0 || len(a.BackedUp) != 0 || len(a.Failed) != 0 {
		t.Fatal(a)
	}
}
