package gitservice

import (
	"os"
	"otto/internal/core"
	"path/filepath"
	"testing"
)

func TestCollectionFilesRefuseAllTargetsBeforeAnyWriteAndSkipLinks(t *testing.T) {
	g, root := fixture(t)
	outside := filepath.Join(t.TempDir(), "precious.json")
	if err := os.WriteFile(outside, []byte("precious"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "collections"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "collections", "Pay.json")); err != nil {
		t.Fatal(err)
	}
	err := g.WriteCollectionFiles([]CollectionFile{{Name: CollectionRelativePath("first"), Content: "first"}, {Name: CollectionRelativePath("Pay"), Content: "overwrite"}})
	errorKind(t, err, core.Invalid)
	if _, err := os.Stat(filepath.Join(root, "collections", "first.json")); !os.IsNotExist(err) {
		t.Fatal("partial write before refusal")
	}
	data, _ := os.ReadFile(outside)
	if string(data) != "precious" {
		t.Fatal("outside modified")
	}
	if files := ReadCollectionFiles(root); len(files) != 0 {
		t.Fatal("symlink was read")
	}
}
func TestCollectionWriteIsAtomicAndFlattensSeparators(t *testing.T) {
	g, root := fixture(t)
	if got := CollectionRelativePath(`a/b\c`); got != "collections/a_b_c.json" {
		t.Fatal(got)
	}
	err := g.WriteCollectionFiles([]CollectionFile{{Name: CollectionRelativePath("A"), Content: "{}"}, {Name: CollectionRelativePath("B.json"), Content: "{\"b\":1}"}})
	if err != nil {
		t.Fatal(err)
	}
	files := ReadCollectionFiles(root)
	if len(files) != 2 {
		t.Fatal(files)
	}
	entries, err := os.ReadDir(filepath.Join(root, "collections"))
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
}
