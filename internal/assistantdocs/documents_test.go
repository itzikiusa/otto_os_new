package assistantdocs

import (
	"errors"
	"os"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"testing"
)

func kind(t *testing.T, e error, k core.Kind) {
	t.Helper()
	var d core.Error
	if !errors.As(e, &d) || d.Kind != k {
		t.Fatalf("error %v want %v", e, k)
	}
}
func TestMemorySourceCASSeedAndPathVersion(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	missing, e := ReadMemory(a)
	if e != nil || missing.Exists || missing.Content != "" || missing.Path == nil {
		t.Fatalf("missing %#v %v", missing, e)
	}
	if _, e = os.Stat(filepath.Join(a, "memory")); !os.IsNotExist(e) {
		t.Fatal("read provisioned memory")
	}
	other, e := ReadMemory(b)
	if e != nil || other.Version == missing.Version {
		t.Fatal("version must be path-bound")
	}
	saved, e := SaveMemory(a, missing.Version, "notes\n")
	if e != nil || saved.Content != "notes\n" || !saved.Exists {
		t.Fatalf("saved %#v %v", saved, e)
	}
	if e = SeedMemory(a, "replace"); e != nil {
		t.Fatal(e)
	}
	got, _ := ReadMemory(a)
	if got.Content != "notes\n" {
		t.Fatal("seed replaced edits")
	}
	_, e = SaveMemory(a, missing.Version, "stale")
	kind(t, e, core.Conflict)
	if e = SeedMemory(b, "seed"); e != nil {
		t.Fatal(e)
	}
	got, _ = ReadMemory(b)
	if got.Content != "seed" {
		t.Fatal(got)
	}
}
func TestDocumentLinkSizeUTF8Guards(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "target")
	os.WriteFile(outside, []byte("private"), 0600)
	os.Mkdir(filepath.Join(root, "memory"), 0700)
	path := filepath.Join(root, "memory", "notes.md")
	os.Symlink(outside, path)
	_, e := ReadMemory(root)
	kind(t, e, core.Forbidden)
	os.Remove(path)
	os.Link(outside, path)
	_, e = ReadMemory(root)
	kind(t, e, core.Forbidden)
	os.Remove(path)
	os.WriteFile(path, []byte{255}, 0600)
	_, e = ReadMemory(root)
	kind(t, e, core.Invalid)
	os.WriteFile(path, []byte(strings.Repeat("x", MaxDocumentBytes+1)), 0600)
	_, e = ReadMemory(root)
	kind(t, e, core.Invalid)
	os.Remove(path)
	os.Mkdir(path, 0700)
	_, e = ReadMemory(root)
	kind(t, e, core.Forbidden)
	os.Remove(path)
	os.Remove(filepath.Dir(path))
	os.Symlink(filepath.Dir(outside), filepath.Join(root, "memory"))
	_, e = ReadMemory(root)
	kind(t, e, core.Forbidden)
}
func TestProfileSourceCASAndDistinctVersion(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	x, e := ReadProfile(a)
	if e != nil || x.Exists {
		t.Fatal(x, e)
	}
	y, _ := ReadProfile(b)
	if x.Version != y.Version {
		t.Fatal("profile version is not path-bound")
	}
	saved, e := SaveProfile(a, x.Version, "")
	if e != nil || !saved.Exists || saved.Version == x.Version {
		t.Fatal(saved, e)
	}
	_, e = SaveProfile(a, x.Version, "stale")
	kind(t, e, core.Conflict)
	_, e = SaveProfile(a, saved.Version, strings.Repeat("a", MaxProfileBytes+1))
	kind(t, e, core.Invalid)
	os.Remove(filepath.Join(a, "profile.md"))
	os.Symlink(filepath.Join(b, "nothing"), filepath.Join(a, "profile.md"))
	_, e = ReadProfile(a)
	kind(t, e, core.Forbidden)
}
func TestItemSourceTagsAndContentAddressedEdit(t *testing.T) {
	md := "# Scout\r\n## People\r\n- [SLACK] Dana\r\n  - nested\r\n* [run] CI\r\n- [bogus] preserved\r\n"
	items := ParseItems(md)
	if len(items) != 3 || items[0].Line != 2 || items[0].Source != "slack" || items[0].Section != "People" || items[2].Text != "[bogus] preserved" {
		t.Fatalf("%#v", items)
	}
	s := "updated"
	got, e := EditItem(md, 2, items[0].Raw, &s)
	if e != nil || !strings.Contains(got, "- [slack] updated\n") || strings.Contains(got, "\r") {
		t.Fatal(got, e)
	}
	_, e = EditItem(md, 2, "wrong", nil)
	kind(t, e, core.Conflict)
	s = "\n"
	_, e = EditItem(md, 2, items[0].Raw, &s)
	kind(t, e, core.Invalid)
	got, e = EditItem(md, 4, items[1].Raw, nil)
	if e != nil || strings.Contains(got, "CI") || !strings.HasSuffix(got, "\n") {
		t.Fatal(got, e)
	}
}

func TestMemoryConcurrentCASAndSelectedRootSemantics(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "selected")
	os.Mkdir(root, 0700)
	missing, _ := ReadMemory(root)
	results := make(chan error, 2)
	for _, content := range []string{"one", "two"} {
		go func(s string) { _, e := SaveMemory(root, missing.Version, s); results <- e }(content)
	}
	ok, conflicts := 0, 0
	for i := 0; i < 2; i++ {
		e := <-results
		if e == nil {
			ok++
		} else {
			kind(t, e, core.Conflict)
			conflicts++
		}
	}
	if ok != 1 || conflicts != 1 {
		t.Fatal(ok, conflicts)
	}
	link := filepath.Join(base, "alias")
	os.Symlink(root, link)
	doc, e := ReadMemory(link)
	if e != nil || !doc.Exists {
		t.Fatal(doc, e)
	}
	if doc.Version == missing.Version {
		t.Fatal("different spelling must hash distinctly")
	}
	os.Mkdir(filepath.Join(root, "child"), 0700)
	raw := link + "/child/.."
	d, e := ReadMemory(raw)
	if e != nil || !d.Exists || *d.Path != raw+"/memory/notes.md" {
		t.Fatal(d, e)
	}
	for _, id := range []string{"", ".", "..", "a/b", "a\\b", "a\x00b"} {
		if AssistantDir(base, id) != base+"/personal/assistant/invalid" {
			t.Fatal(id)
		}
	}
	if AssistantDir(base, "user.name") != base+"/personal/assistant/user.name" {
		t.Fatal("safe component")
	}
}
func TestProfileHardLinkUTF8AndLimit(t *testing.T) {
	a := t.TempDir()
	p := filepath.Join(a, "profile.md")
	outside := filepath.Join(t.TempDir(), "outside")
	os.WriteFile(outside, []byte("untouched"), 0600)
	os.Link(outside, p)
	_, e := ReadProfile(a)
	kind(t, e, core.Forbidden)
	os.Remove(p)
	os.WriteFile(p, []byte{255}, 0600)
	_, e = ReadProfile(a)
	kind(t, e, core.Invalid)
	os.WriteFile(p, []byte(strings.Repeat("x", MaxProfileBytes+1)), 0600)
	_, e = ReadProfile(a)
	kind(t, e, core.Invalid)
	b, _ := os.ReadFile(outside)
	if string(b) != "untouched" {
		t.Fatal("outside file altered")
	}
}
