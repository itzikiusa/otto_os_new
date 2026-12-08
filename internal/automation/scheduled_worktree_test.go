package automation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
)

func TestScheduledWorktreeSourceCWDWithoutExistingBaseUsesScratch(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	task := serviceTask(t, o.Tasks)
	task.Sandbox = "worktree"
	task.CWD = filepath.Join(t.TempDir(), "missing")
	got, e := s.resolveCWD(context.Background(), task)
	must(t, e)
	want := filepath.Join(s.taskDir(task.ID), "work")
	if got != want {
		t.Fatal(got, want)
	}
	st, e := os.Stat(got)
	must(t, e)
	if !st.IsDir() {
		t.Fatal(st)
	}
	task.Sandbox = "none"
	task.CWD = " " + t.TempDir() + " "
	got, e = s.resolveCWD(context.Background(), task)
	must(t, e)
	if got != task.CWD[1:len(task.CWD)-1] {
		t.Fatal(got)
	}
}
func TestScheduledWorktreeSourceGCSelectionIsNewestDirectoriesOnly(t *testing.T) {
	dir := t.TempDir()
	for _, s := range []string{"20260101T000000Z", "20260102T000000Z", "20260103T000000Z", "20260104T000000Z", "20260105T000000Z"} {
		must(t, os.Mkdir(filepath.Join(dir, s), 0700))
	}
	must(t, os.WriteFile(filepath.Join(dir, "older-file"), nil, 0600))
	if e := os.Mkdir(filepath.Join(dir, string([]byte{'b', 0xff})), 0700); e != nil && !errors.Is(e, syscall.EILSEQ) {
		t.Fatal(e)
	} // APFS rejects invalid UTF-8 before enumeration.
	got := worktreeStampsToRemove(dir, 3)
	want := []string{"20260102T000000Z", "20260101T000000Z"}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got, want)
	}
	// Source follows directory symlinks during enumeration and includes safe
	// names lexically, without treating a symlink as ownership of its target.
	must(t, os.Symlink(t.TempDir(), filepath.Join(dir, "20260106T000000Z")))
	got = worktreeStampsToRemove(dir, 3)
	want = []string{"20260103T000000Z", "20260102T000000Z", "20260101T000000Z"}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got, want)
	}
	if got := worktreeStampsToRemove(filepath.Join(dir, "missing"), 3); got != nil {
		t.Fatal(got)
	}
}
