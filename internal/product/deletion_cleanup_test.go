package product

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestSourceDeletionDirectoryRemovalKeepsRegularRootAndUnlinksRootSymlink(t *testing.T) {
	root := t.TempDir()
	regular := filepath.Join(root, "regular")
	if e := os.WriteFile(regular, []byte("retain regular root"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := removeDeletionDirectory(regular); !errors.Is(e, syscall.ENOTDIR) {
		t.Fatal("source regular root must fail ENOTDIR", e)
	}
	if b, e := os.ReadFile(regular); e != nil || string(b) != "retain regular root" {
		t.Fatal(string(b), e)
	}
	target := filepath.Join(root, "target")
	if e := os.Mkdir(target, 0700); e != nil {
		t.Fatal(e)
	}
	sentinel := filepath.Join(target, "sentinel")
	if e := os.WriteFile(sentinel, []byte("retained target"), 0600); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(root, "link")
	if e := os.Symlink(target, link); e != nil {
		t.Fatal(e)
	}
	if e := removeDeletionDirectory(link); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Lstat(link); !os.IsNotExist(e) {
		t.Fatal("source root symlink must be removed", e)
	}
	if b, e := os.ReadFile(sentinel); e != nil || string(b) != "retained target" {
		t.Fatal(string(b), e)
	}
}
func TestSourceDeletionDirectoryRemovalRecursesWithoutFollowingNestedSymlinks(t *testing.T) {
	outer := t.TempDir()
	target := filepath.Join(outer, "target")
	if e := os.Mkdir(target, 0700); e != nil {
		t.Fatal(e)
	}
	sentinel := filepath.Join(target, "sentinel")
	if e := os.WriteFile(sentinel, []byte("outside subtree"), 0600); e != nil {
		t.Fatal(e)
	}
	tree := filepath.Join(outer, "tree")
	if e := os.MkdirAll(filepath.Join(tree, "nested"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(tree, "nested", "file"), []byte("remove nested file"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(target, filepath.Join(tree, "nested", "directory-link")); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(sentinel, filepath.Join(tree, "file-link")); e != nil {
		t.Fatal(e)
	}
	if e := removeDeletionDirectory(tree); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(tree); !os.IsNotExist(e) {
		t.Fatal("source directory recursion must remove subtree", e)
	}
	if b, e := os.ReadFile(sentinel); e != nil || string(b) != "outside subtree" {
		t.Fatal(string(b), e)
	}
}
