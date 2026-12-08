package fsidentity

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCanonicalResolvesAliasWithoutCollapsingHardlinkPaths(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(target, "item")
	if err := os.WriteFile(file, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(target, alias); err != nil {
		t.Fatal(err)
	}
	actual, err := Canonical(file)
	if err != nil || !filepath.IsAbs(actual) {
		t.Fatal(actual, err)
	}
	resolved, err := Canonical(filepath.Join(alias, "item"))
	if err != nil || resolved != actual {
		t.Fatal("symlink alias differs", resolved, actual, err)
	}
	hardlink := filepath.Join(target, "other")
	if err := os.Link(file, hardlink); err != nil {
		t.Fatal(err)
	}
	distinct, err := Canonical(hardlink)
	if err != nil || distinct == actual {
		t.Fatal("hardlink names collapsed", distinct, actual, err)
	}
	if got, err := Canonical(filepath.Join(root, "missing")); !errors.Is(err, os.ErrNotExist) || got != "" {
		t.Fatal("missing path result", got, err)
	}
}

func TestCanonicalRelativePath(t *testing.T) {
	// No process-global chdir: use the package's existing directory and compare
	// the absolute spelling against the same platform canonical implementation.
	absolute, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	want, err := Canonical(absolute)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Canonical(".")
	if err != nil || got != want {
		t.Fatal(got, want, err)
	}
}
