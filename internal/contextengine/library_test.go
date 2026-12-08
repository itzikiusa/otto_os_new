package contextengine

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLibrarySourceMetadataExternalCacheRefreshAndPathPolicy(t *testing.T) {
	l := NewLibrary(t.TempDir())
	body := "---\ndescription: 'method'\ncategory: science\nversion: 0\n---\nbody"
	if err := l.PutSkill("safe_name", body); err != nil {
		t.Fatal(err)
	}
	s := l.GetSkill("safe_name")
	if s == nil || s.Description != "method" || s.Category != "science" || s.Version != 0 {
		t.Fatal(s)
	}
	writeFixture(t, filepath.Join(l.Root, "skills", "safe_name", "SKILL.md"), "changed externally with a different length")
	s = l.GetSkill("safe_name")
	if s == nil || s.Description != "" || s.Version != 1 {
		t.Fatal(s)
	}
	for _, name := range []string{"", "..", "a/b", "é", "a.b"} {
		if err := l.PutSkill(name, "x"); err == nil || l.GetSkill(name) != nil {
			t.Fatal(name, err)
		}
	}
	if err := l.CreateSkill("starter", "", "", nil); err != nil {
		t.Fatal(err)
	}
	s = l.GetSkill("starter")
	if s == nil || s.Category != "development" || !strings.Contains(s.Description, "What starter does") {
		t.Fatal(s)
	}
	if err := l.CreateSkill("starter", "", "", nil); !os.IsExist(err) {
		t.Fatal(err)
	}
	if err := l.CreateSkillFile("starter", "scripts/a.sh", "first"); err != nil {
		t.Fatal(err)
	}
	if err := l.CreateSkillFile("starter", "scripts/a.sh", "second"); !os.IsExist(err) {
		t.Fatal(err)
	}
	if err := l.DeleteSkillFile("starter", "SKILL.md"); err == nil {
		t.Fatal("primary file deleted")
	}
	for _, rel := range []string{"../outside", "a//b", "a/./b", `a\b`, "/abs"} {
		if err := l.WriteSkillFile("starter", rel, "bad"); err == nil {
			t.Fatal(rel)
		}
	}
	if err := l.WriteSkillFile("starter", "too-big", strings.Repeat("x", 2*1024*1024+1)); err == nil {
		t.Fatal("size cap lost")
	}
	if err := l.WriteSkillFile("starter", "binary.dat", "x\x00y"); err != nil {
		t.Fatal(err)
	}
	content, binary, ok := l.ReadSkillFile("starter", "binary.dat")
	if !ok || !binary || content != "x\x00y" {
		t.Fatal(content, binary, ok)
	}
	files := l.ListSkillFiles("starter")
	if len(files) != 3 || files[0].Path != "SKILL.md" {
		t.Fatal(files)
	}
}
func zipFixture(t *testing.T, entries [][2]string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, e := range entries {
		w, err := z.Create(e[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(e[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func TestLibraryZipImportRootSelectionSafetyAndModes(t *testing.T) {
	l := NewLibrary(t.TempDir())
	raw := zipFixture(t, [][2]string{{"wrapper/method/SKILL.md", "body"}, {"wrapper/method/scripts/run.sh", "echo fixture"}, {"outside.txt", "ignore"}})
	name, err := l.ImportZIP(raw, nil)
	if err != nil || name != "method" {
		t.Fatal(name, err)
	}
	if s := l.GetSkill(name); s == nil || s.Body != "body" {
		t.Fatal(s)
	}
	if info, err := os.Stat(filepath.Join(l.Root, "skills", name, "scripts", "run.sh")); err != nil || info.Mode().Perm() != 0755 {
		t.Fatal(info, err)
	}
	override := "renamed"
	name, err = l.ImportZIP(zipFixture(t, [][2]string{{"SKILL.md", "root"}}), &override)
	if err != nil || name != "renamed" {
		t.Fatal(name, err)
	}
	if _, err = l.ImportZIP(zipFixture(t, [][2]string{{"SKILL.md", "root"}}), nil); err == nil {
		t.Fatal("rootless name invented")
	}
	if _, err = l.ImportZIP(zipFixture(t, [][2]string{{"method/SKILL.md", "body"}, {"../escape", "bad"}}), nil); err == nil {
		t.Fatal("zip slip accepted")
	}
}

// zip9.0.4/src/path.rs normalizes enclosed names before library safe_rel.
// Earlier zip2 behavior retained parent components; the pinned source uses9.
func TestZIP904NormalizesEnclosedParentComponents(t *testing.T) {
	l := NewLibrary(t.TempDir())
	raw := zipFixture(t, [][2]string{{"method/SKILL.md", "body"}, {"method/sub/../asset.txt", "normalized"}})
	name, err := l.ImportZIP(raw, nil)
	if err != nil || name != "method" {
		t.Fatal(name, err)
	}
	body, binary, ok := l.ReadSkillFile("method", "asset.txt")
	if !ok || binary || body != "normalized" {
		t.Fatal(body, binary, ok)
	}
	if _, err = l.ImportZIP(zipFixture(t, [][2]string{{"other/SKILL.md", "body"}, {"other/../../outside", "reject"}}), nil); err == nil {
		t.Fatal("parent underflow accepted")
	}
}
func TestZIP904NormalizesWindowsSeparatorsAndLeadingRoots(t *testing.T) {
	for _, archivePath := range []string{`method\SKILL.md`, `C:\method\SKILL.md`, `/method/SKILL.md`} {
		l := NewLibrary(t.TempDir())
		name, err := l.ImportZIP(zipFixture(t, [][2]string{{archivePath, "body"}}), nil)
		if err != nil || name != "method" {
			t.Fatal(archivePath, name, err)
		}
		if l.GetSkill(name) == nil {
			t.Fatal("normalized archive missing skill", archivePath)
		}
	}
}

func TestRustLineSemanticsPreserveFinalBareCR(t *testing.T) {
	got := rustLines("a\r\nb\r")
	if len(got) != 2 || got[0] != "a" || got[1] != "b\r" {
		t.Fatalf("%q", got)
	}
}

func TestSkillDeleteErrorValidatesNameBeforePrimaryFile(t *testing.T) {
	l := NewLibrary(t.TempDir())
	err := l.DeleteSkillFile("../unsafe", "SKILL.md")
	if err == nil || !strings.Contains(err.Error(), "unsafe skill name") {
		t.Fatal(err)
	}
}

func TestLibraryEntriesCacheDeletionAndMarkerPreservation(t *testing.T) {
	l := NewLibrary(t.TempDir())
	for _, name := range []string{"z", "a"} {
		if err := l.PutSoul(name, "soul-"+name); err != nil {
			t.Fatal(err)
		}
		if err := l.PutContext(name, "context-"+name); err != nil {
			t.Fatal(err)
		}
	}
	souls, contexts := l.ListSouls(), l.ListContext()
	if len(souls) != 2 || souls[0].Name != "a" || len(contexts) != 2 || contexts[1].Name != "z" {
		t.Fatal(souls, contexts)
	}
	if got := l.GetContext("a"); got == nil || got.Body != "context-a" {
		t.Fatal(got)
	}
	if err := l.DeleteContext("a"); err != nil {
		t.Fatal(err)
	}
	if err := l.DeleteSoul("z"); err != nil {
		t.Fatal(err)
	}
	if l.GetContext("a") != nil || l.GetSoul("z") != nil {
		t.Fatal("deleted entries remain")
	}
	if err := l.DeleteSoul("missing"); err != nil {
		t.Fatal(err)
	}
	if err := l.PutContext("../unsafe", "bad"); err == nil {
		t.Fatal("context path escaped")
	}
	if err := l.PutSkill("cached", "cached body"); err != nil {
		t.Fatal(err)
	}
	if l.GetSkill("cached") == nil {
		t.Fatal("missing cachedskill")
	}
	if err := l.DeleteSkill("cached"); err != nil {
		t.Fatal(err)
	}
	if l.GetSkill("cached") != nil {
		t.Fatal("cache outlived deletedfile")
	}
	existing := "before\x00\n" + Start + "\nold\n" + End + "\nafter\r"
	if got := MergeOttoRegion(existing, "new"); got != "before\x00\n"+Start+"\nnew\n"+End+"\nafter\r" {
		t.Fatalf("outside bytes changed %q", got)
	}
	if got := MergeOttoRegion("tail\n", "new"); got != "tail\n\n"+Start+"\nnew\n"+End {
		t.Fatal(got)
	}
}

func TestSourceLibraryIOKindsAndDisplay(t *testing.T) {
	l := NewLibrary(t.TempDir())
	err := l.WriteSkillFile("safe", "../escape", "no")
	if !errors.Is(err, os.ErrInvalid) || err.Error() != "unsafe path" {
		t.Fatalf("source InvalidInput display: %v", err)
	}
	for _, raw := range [][]byte{zipFixture(t, [][2]string{{"no-skill.txt", "x"}}), zipFixture(t, [][2]string{{"skill/SKILL.md", "body"}, {"../escape", "bad"}}), zipFixture(t, [][2]string{{"skill/SKILL.md", strings.Repeat("x", 16*1024*1024+1)}})} {
		_, err = l.ImportZIP(raw, nil)
		if err == nil || !errors.Is(err, ErrInvalidData) || errors.Is(err, os.ErrInvalid) {
			t.Fatalf("source InvalidData kind: %v", err)
		}
	}
}

func TestZIP904VerbatimPathSourceVectors(t *testing.T) {
	for _, name := range []string{`\\?\C:\foo\bar.txt`, `\\?\UNC\server\share\foo\bar.txt`, `\\.\C:\foo\bar.txt`} {
		path, ok := enclosedZIP(name)
		if !ok || path != "foo/bar.txt" {
			t.Fatal(name, path, ok)
		}
	}
	for _, name := range []string{`\\?\C:\..\..\etc\passwd`, `\\?\C:\../b`, `\\?\C:\a/../../b`, `\\?\UNC\server\share\../b`, `\\?\C:\a\..\../b`, `\\?\C:\..\b`, "../b"} {
		if path, ok := enclosedZIP(name); ok {
			t.Fatal("source zip9 path.rs refusal", name, path)
		}
	}
}
func TestZIP904RecognizesBackslashDirectoryEntries(t *testing.T) {
	l := NewLibrary(t.TempDir())
	name, err := l.ImportZIP(zipFixture(t, [][2]string{{"method/SKILL.md", "body"}, {`method/assets\`, ""}, {`method/assets\file.txt`, "asset"}}), nil)
	if err != nil || name != "method" {
		t.Fatal(name, err)
	}
	content, _, ok := l.ReadSkillFile("method", "assets/file.txt")
	if !ok || content != "asset" {
		t.Fatal(content, ok)
	}
}
