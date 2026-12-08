package workflows

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func heldOrphanCleanup(t *testing.T) (string, *os.Root, *os.File, *os.File, map[string]os.FileInfo) {
	t.Helper()
	base := t.TempDir()
	if e := os.Mkdir(filepath.Join(base, "run"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(base, "run/context.md"), []byte("original owned context"), 0600); e != nil {
		t.Fatal(e)
	}
	root, e := os.OpenRoot(base)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { root.Close() })
	directory, e := root.OpenRoot("run")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { directory.Close() })
	file, e := directory.Open(".")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { file.Close() })
	parent, e := root.Open(".")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { parent.Close() })
	info, e := directory.Lstat("context.md")
	if e != nil {
		t.Fatal(e)
	}
	return base, directory, file, parent, map[string]os.FileInfo{"context.md": info}
}
func TestResidualOrphanCleanupPreservesReplacementTreeAfterOwnershipChecks(t *testing.T) {
	t.Parallel()
	base, directory, file, parent, files := heldOrphanCleanup(t)
	runDir := filepath.Join(base, "run")
	if e := os.Rename(runDir, runDir+"-original"); e != nil {
		t.Fatal(e)
	}
	keep := filepath.Join(runDir, "unknown-worktree/user-work.txt")
	if e := os.MkdirAll(filepath.Dir(keep), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(keep, []byte("replacement user work"), 0600); e != nil {
		t.Fatal(e)
	}
	removeOrphanContextFiles(context.Background(), directory, file, parent, "run", files)
	if data, e := os.ReadFile(keep); e != nil || string(data) != "replacement user work" {
		t.Fatal("replacement directory data lost", e)
	}
	if _, e := os.Lstat(filepath.Join(base, "run-original/context.md")); !os.IsNotExist(e) {
		t.Fatal("cleanup did not use original held descriptor", e)
	}
}
func TestResidualOrphanCleanupPreservesLateUnknownWorktreeAndChangedContext(t *testing.T) {
	t.Parallel()
	base, directory, file, parent, files := heldOrphanCleanup(t)
	keep := filepath.Join(base, "run/unknown-worktree/user-work.txt")
	if e := os.MkdirAll(filepath.Dir(keep), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(keep, []byte("late work"), 0600); e != nil {
		t.Fatal(e)
	}
	changed := filepath.Join(base, "run/context.md")
	if e := os.WriteFile(changed, []byte("user edited this context after enumeration"), 0600); e != nil {
		t.Fatal(e)
	}
	removeOrphanContextFiles(context.Background(), directory, file, parent, "run", files)
	for path, want := range map[string]string{keep: "late work", changed: "user edited this context after enumeration"} {
		if got, e := os.ReadFile(path); e != nil || string(got) != want {
			t.Fatal("late content lost", path, e)
		}
	}
}
func TestResidualOrphanCleanupDirectoryRemovalCannotUnlinkReplacementFile(t *testing.T) {
	t.Parallel()
	base, directory, file, parent, files := heldOrphanCleanup(t)
	runDir := filepath.Join(base, "run")
	if e := os.Rename(runDir, runDir+"-original"); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(runDir, []byte("replacement regular user file"), 0600); e != nil {
		t.Fatal(e)
	}
	removeOrphanContextFiles(context.Background(), directory, file, parent, "run", files)
	if got, e := os.ReadFile(runDir); e != nil || string(got) != "replacement regular user file" {
		t.Fatal("directory removal unlinked replacement file", e)
	}
}
