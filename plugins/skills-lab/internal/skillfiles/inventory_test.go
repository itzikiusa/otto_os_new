package skillfiles

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestListMatchesNativeLibraryInventory(t *testing.T) {
	root := t.TempDir()
	files := map[string][]byte{
		"SKILL.md": []byte("fixture\n"),
		".local":   {0},
		"a/nested": append(bytes.Repeat([]byte{'x'}, 511), 0),
		"a/text":   {255, 254},
		"z.dat":    append(bytes.Repeat([]byte{'x'}, 512), 0),
	}
	for name, body := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("a", filepath.Join(root, "link-directory")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("z.dat", filepath.Join(root, "link-file")); err != nil {
		t.Fatal(err)
	}
	want := []Entry{
		{Path: ".local", Size: 1, Binary: true}, {Path: "SKILL.md", Size: 8},
		{Path: "a/nested", Size: 512, Binary: true}, {Path: "a/text", Size: 2}, {Path: "z.dat", Size: 513},
	}
	got, err := List(root)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("inventory = %+v, error = %v; want %+v", got, err, want)
	}
}

func TestListReportsEmptyTreeAndRejectsRelativeRoot(t *testing.T) {
	if got, err := List(t.TempDir()); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty tree = %#v, %v", got, err)
	}
	if _, err := List("relative"); err == nil {
		t.Fatal("accepted a relative private root")
	}
}
