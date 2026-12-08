package libraryhttp

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/backup/archivefs"
)

func TestSkillBackupExclusiveMovePreservesAnOccupiedLeaf(t *testing.T) {
	root := t.TempDir()
	sourceDir := filepath.Join(root, "skills")
	backupDir := filepath.Join(root, "skills-backup")
	original := filepath.Join(sourceDir, "fixture")
	writeFixture(t, filepath.Join(original, "SKILL.md"), "owned source fixture")
	want, err := os.Stat(original)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(backupDir, 0700); err != nil {
		t.Fatal(err)
	}
	openedRoot, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer openedRoot.Close()

	const collision = "fixture-1-01234567890123456789012345"
	occupied := filepath.Join(backupDir, collision)
	// Create the empty leaf after the root directory descriptor is held.
	if err := os.Mkdir(occupied, 0700); err != nil {
		t.Fatal(err)
	}
	occupiedBefore, err := os.Stat(occupied)
	if err != nil {
		t.Fatal(err)
	}
	if err := archivefs.RenameChildrenNoReplace(openedRoot, "skills", "fixture", "skills-backup", collision); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("expected kernel to reject an occupied backup child: %v", err)
	}
	occupiedAfter, err := os.Stat(occupied)
	if err != nil || !os.SameFile(occupiedBefore, occupiedAfter) {
		t.Fatalf("exclusive move replaced the occupied directory: %v", err)
	}
	stillLive, err := os.Stat(original)
	if err != nil || !os.SameFile(want, stillLive) {
		t.Fatalf("failed backup changed the source directory: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(original, "SKILL.md")); err != nil || string(got) != "owned source fixture" {
		t.Fatalf("failed backup changed the source bytes: %q (%v)", got, err)
	}
	const free = "fixture-2-01234567890123456789012345"
	if err := archivefs.RenameChildrenNoReplace(openedRoot, "skills", "fixture", "skills-backup", free); err != nil {
		t.Fatal(err)
	}
	moved, err := os.Stat(filepath.Join(backupDir, free))
	if err != nil || !os.SameFile(want, moved) {
		t.Fatalf("successful backup did not move the exact tree: %v", err)
	}
	if _, err := os.Stat(original); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("published backup left a live copy: %v", err)
	}
}
