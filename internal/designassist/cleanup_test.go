package designassist

import (
	"os"
	"path/filepath"
	"testing"
)

func TestContextCleanupSourceRetainsFileRootsAndOutputDirectories(t *testing.T) {
	dir := t.TempDir()
	refs := filepath.Join(dir, "refs")
	findings := filepath.Join(dir, "findings.json")
	if e := os.WriteFile(refs, []byte("retain regular root"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(findings, 0700); e != nil {
		t.Fatal(e)
	}
	if e := writeContext(dir, Assembled{}); e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(refs)
	if e != nil || string(b) != "retain regular root" {
		t.Fatal("remove_dir_all deleted regular root", string(b), e)
	}
	if info, e := os.Stat(findings); e != nil || !info.IsDir() {
		t.Fatal("remove_file deleted directory", info, e)
	}
	if e = writeContext(dir, Assembled{RefFiles: []ReferenceFile{{Label: "R1", Body: []byte(`{}`)}}}); e == nil {
		t.Fatal("regular refs root must prevent directory creation")
	}
}
func TestContextCleanupSourceUnlinksSymlinkWithoutTargetRemoval(t *testing.T) {
	dir, target := t.TempDir(), t.TempDir()
	marker := filepath.Join(target, "preserve")
	if e := os.WriteFile(marker, []byte("target bytes"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(target, filepath.Join(dir, "refs")); e != nil {
		t.Fatal(e)
	}
	if e := writeContext(dir, Assembled{}); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Lstat(filepath.Join(dir, "refs")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	b, e := os.ReadFile(marker)
	if e != nil || string(b) != "target bytes" {
		t.Fatal(string(b), e)
	}
}
