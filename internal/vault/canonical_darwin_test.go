//go:build darwin && cgo

package vault

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestSourceDarwinCanonicalUsesActualSpellingAndPreservesHardlinkPaths(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "Actual.md")
	if err := os.WriteFile(source, []byte("private fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	actual, err := canonical(source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(root, "actual.md")); err == nil {
		alias, err := canonical(filepath.Join(root, "actual.md"))
		if err != nil || alias != actual {
			t.Fatal("case alias canonical path", alias, actual, err)
		}
	}
	link := filepath.Join(root, "Distinct.md")
	if err = os.Link(source, link); err != nil {
		t.Fatal(err)
	}
	linked, err := canonical(link)
	if err != nil || linked == actual {
		t.Fatal("distinct hardlink canonical paths collapsed", linked, actual, err)
	}
	if _, err = canonical(source + "\x00suffix"); !errors.Is(err, syscall.EINVAL) {
		t.Fatal("NUL not rejected", err)
	}
	if _, err = canonical(filepath.Join(root, "missing")); !errors.Is(err, syscall.ENOENT) {
		t.Fatal("missing errno lost", err)
	}
	if _, err = canonical(""); !errors.Is(err, syscall.ENOENT) {
		t.Fatal("empty path canonicalization differs", err)
	}
}
