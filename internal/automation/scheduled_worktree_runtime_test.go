//go:build automation_worktree && !otto_git_plugin_only

package automation

import (
	"context"
	"os"
	"otto/internal/gitservice"
	"path/filepath"
	"strings"
	"testing"
)

func privateScheduledGit(t *testing.T, commit bool) (*gitservice.LocalGit, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_AUTHOR_NAME", "Private Fixture")
	t.Setenv("GIT_AUTHOR_EMAIL", "private@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "Private Fixture")
	t.Setenv("GIT_COMMITTER_EMAIL", "private@example.invalid")
	path := t.TempDir()
	g := gitservice.New(path, gitservice.Options{})
	t.Cleanup(g.Close)
	_, e := g.Run(context.Background(), []string{"init"})
	must(t, e)
	if commit {
		must(t, os.WriteFile(filepath.Join(path, "private.txt"), []byte("private repository"), 0600))
		_, e = g.Run(context.Background(), []string{"add", "private.txt"})
		must(t, e)
		_, e = g.Run(context.Background(), []string{"commit", "-m", "private initial"})
		must(t, e)
	}
	return g, path
}
func TestScheduledWorktreeRuntimeActualProvisionAndFailedRealRepoRefusal(t *testing.T) {
	_, path := privateScheduledGit(t, true)
	s, o := scheduledServiceFixture(t)
	task := serviceTask(t, o.Tasks)
	task.Sandbox = "worktree"
	task.CWD = path
	cwd, e := s.resolveCWD(context.Background(), task)
	must(t, e)
	if cwd == path || !strings.HasPrefix(cwd, filepath.Join(s.taskDir(task.ID), "worktrees")+string(os.PathSeparator)) {
		t.Fatal(cwd)
	}
	if b, e := os.ReadFile(filepath.Join(cwd, "private.txt")); e != nil || string(b) != "private repository" {
		t.Fatal(string(b), e)
	}
	_, unborn := privateScheduledGit(t, false)
	task.CWD = unborn
	if cwd, e := s.resolveCWD(context.Background(), task); e == nil || cwd != "" || !strings.Contains(e.Error(), "refusing to run in your checkout") {
		t.Fatal(cwd, e)
	}
	task.CWD = t.TempDir()
	cwd, e = s.resolveCWD(context.Background(), task)
	must(t, e)
	if cwd != task.CWD {
		t.Fatal("non-git fallback", cwd, task.CWD)
	}
}
func TestScheduledWorktreeRuntimeActualGCDeletesOldTreesAndBranches(t *testing.T) {
	g, path := privateScheduledGit(t, true)
	s, o := scheduledServiceFixture(t)
	task := serviceTask(t, o.Tasks)
	task.Sandbox = "worktree"
	task.CWD = path
	ctx := context.Background()
	base, e := g.CurrentBranch(ctx)
	must(t, e)
	dir := filepath.Join(s.taskDir(task.ID), "worktrees")
	must(t, os.MkdirAll(dir, 0700))
	stamps := []string{"20260101T000000Z", "20260102T000000Z", "20260103T000000Z", "20260104T000000Z", "20260105T000000Z"}
	for _, stamp := range stamps {
		must(t, g.WorktreeAdd(ctx, filepath.Join(dir, stamp), "otto/scheduled/"+shortTaskID(task.ID)+"/"+stamp, base))
	}
	gcScheduledWorktrees(ctx, g, task.ID, dir, 3)
	for i, stamp := range stamps {
		_, e := os.Stat(filepath.Join(dir, stamp))
		_, branchErr := g.RunRead(ctx, []string{"show-ref", "--verify", "refs/heads/otto/scheduled/" + shortTaskID(task.ID) + "/" + stamp})
		if i < 2 {
			if !os.IsNotExist(e) || branchErr == nil {
				t.Fatal("old tree/branch survived", stamp, e, branchErr)
			}
		} else if e != nil || branchErr != nil {
			t.Fatal("new tree/branch removed", stamp, e, branchErr)
		}
	}
}
