package memory

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestVaultMarkdownRoundTripSource(t *testing.T) {
	m := remoteFixtureMemory("0123456789ABCDEFG")
	m.Title = "Hello, World!"
	m.Body = "## Main\nbody"
	m.Scope = Story
	m.Visibility = "private"
	m.Tags = []string{"a", "b"}
	sr := "issue:42"
	m.SourceRef = &sr
	text := ToMarkdown(&m, []string{"first", "second"})
	if !strings.HasPrefix(text, "---\nid: "+m.ID+"\nkind: fact\ncollection: product\nscope: story\nsource_kind: manual\nsource_ref: issue:42\nvisibility: private\ntags: [a, b]\ntitle: Hello, World!\n---\n\n[[first]] [[second]]\n\n") {
		t.Fatal(text)
	}
	n := ParseToNew(text)
	if n == nil || n.Body != m.Body || n.Title != m.Title || n.Scope != Story || n.Visibility != "private" || len(n.Tags) != 2 || n.SourceRef == nil || *n.SourceRef != sr {
		t.Fatal(n)
	}
	if ParseToNew("no header") == nil {
	} else {
		t.Fatal("accepted missing header")
	}
	if ParseToNew("---\n---\n [[link]]\n \n") == nil {
	} else {
		t.Fatal("accepted empty body")
	}
	n = ParseToNew("---\nscope: unknown\nsource_ref: first\nsource_ref: \ntags: [[[ a, b ]]]\n---\n[[link]]\n\nexternal")
	if n == nil || n.Scope != Workspace || n.SourceRef == nil || *n.SourceRef != "first" || n.Body != "external" || len(n.Tags) != 2 {
		t.Fatal(n)
	}
}
func TestVaultAtomicMissingPublicationAndNonFileRefusal(t *testing.T) {
	v := NewVaultWriter(t.TempDir())
	m := remoteFixtureMemory("0123456789ABCDEFG")
	m.Title = "Hello, World!"
	m.Body = strings.Repeat("complete body\n", 1000)
	if filepath.Base(v.NotePath("w", &m)) != "hello-world-9ABCDEFG.md" {
		t.Fatal(v.NotePath("w", &m))
	}
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := v.WriteMissing("w", &m, nil); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	p := v.NotePath("w", &m)
	b, e := os.ReadFile(p)
	if e != nil || string(b) != ToMarkdown(&m, nil) {
		t.Fatal(e)
	}
	entries, e := os.ReadDir(v.WorkspaceDir("w"))
	if e != nil || len(entries) != 1 {
		t.Fatal(entries, e)
	}
	info, _ := os.Stat(p)
	if info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	if e = os.WriteFile(p, []byte("human edit"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = v.WriteMissing("w", &m, nil); e != nil {
		t.Fatal(e)
	}
	b, _ = os.ReadFile(p)
	if string(b) != "human edit" {
		t.Fatal("overwrote human edit")
	}
	if _, e = v.Write("w", &m, nil); e != nil {
		t.Fatal(e)
	}
	if e = os.Remove(p); e != nil {
		t.Fatal(e)
	}
	if e = os.Mkdir(p, 0700); e != nil {
		t.Fatal(e)
	}
	if _, e = v.WriteMissing("w", &m, nil); e == nil {
		t.Fatal("accepted directory")
	}
	if e = os.Remove(p); e != nil {
		t.Fatal(e)
	}
	target := filepath.Join(t.TempDir(), "owned")
	if e = os.WriteFile(target, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(target, p); e != nil {
		t.Fatal(e)
	}
	if _, e = v.WriteMissing("w", &m, nil); e == nil {
		t.Fatal("accepted symlink")
	}
	b, _ = os.ReadFile(target)
	if string(b) != "keep" {
		t.Fatal("changed symlink target")
	}
}
func TestVaultReadNotesStrictUTF8AndCase(t *testing.T) {
	dir := t.TempDir()
	if e := os.WriteFile(filepath.Join(dir, "a.md"), []byte("---\n---\nexternal body"), 0600); e != nil {
		t.Fatal(e)
	}
	_ = os.WriteFile(filepath.Join(dir, "ignored.MD"), []byte{255}, 0600)
	notes, e := ReadDirNotes(dir)
	if e != nil || len(notes) != 1 || notes[0].Body != "external body" {
		t.Fatal(notes, e)
	}
	_ = os.WriteFile(filepath.Join(dir, "bad.md"), []byte{255}, 0600)
	if _, e = ReadDirNotes(dir); e == nil {
		t.Fatal("accepted invalid UTF8")
	}
}
