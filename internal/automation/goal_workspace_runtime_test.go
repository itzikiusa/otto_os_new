//go:build automation_goal_git && !otto_git_plugin_only

package automation

import (
	"context"
	"os"
	"otto/internal/gitservice"
	"path/filepath"
	"strings"
	"testing"
)

// Root-only actual disposable Git gate. No user checkout/profile is opened.
func TestGoalWorkspaceRuntimeFreshResumeReattachAndRegisteredRefusal(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	repo := filepath.Join(root, "repository")
	must(t, os.MkdirAll(repo, 0700))
	t.Setenv("HOME", filepath.Join(root, "home"))
	must(t, os.MkdirAll(os.Getenv("HOME"), 0700))
	git := gitservice.New(repo, gitservice.Options{Lifecycle: ctx})
	defer git.Close()
	_, e := git.Run(ctx, []string{"init"})
	must(t, e)
	for _, args := range [][]string{{"config", "user.name", "Private Fixture"}, {"config", "user.email", "fixture@example.invalid"}} {
		_, e = git.Run(ctx, args)
		must(t, e)
	}
	must(t, os.WriteFile(filepath.Join(repo, "base.txt"), []byte("base\n"), 0600))
	_, e = git.Run(ctx, []string{"add", "base.txt"})
	must(t, e)
	_, e = git.Run(ctx, []string{"commit", "-m", "private base"})
	must(t, e)
	base, e := git.RevParse(ctx, "HEAD")
	must(t, e)
	loop := GoalLoop{ID: "01PRIVATEGOALWORKTREE", RepoPath: repo, Config: GoalLoopConfig{Mode: "build"}}
	data := filepath.Join(root, "data")
	first, e := ProvisionGoalWorktree(ctx, data, loop)
	must(t, e)
	if first.Branch != "goal-loop/"+loop.ID || first.Base != base {
		t.Fatal(first)
	}
	if _, e = ProvisionGoalWorktree(ctx, data, loop); e == nil || !strings.Contains(e.Error(), "already registered (refusing to reuse)") {
		t.Fatal("unrecorded registered tree reused", e)
	}
	wt := gitservice.New(first.Path, gitservice.Options{Lifecycle: ctx})
	defer wt.Close()
	must(t, os.WriteFile(filepath.Join(first.Path, "agent.txt"), []byte("preserve agent work\n"), 0600))
	_, e = wt.Run(ctx, []string{"add", "agent.txt"})
	must(t, e)
	_, e = wt.Run(ctx, []string{"commit", "-m", "private agent commit"})
	must(t, e)
	head, e := wt.RevParse(ctx, "HEAD")
	must(t, e)
	loop.Branch = &first.Branch
	loop.WorktreePath = &first.Path
	loop.BaseCommit = &first.Base
	resumed, e := ProvisionGoalWorktree(ctx, data, loop)
	must(t, e)
	if resumed != first {
		t.Fatal(resumed, first)
	}
	must(t, git.WorktreeRemoveChecked(ctx, first.Path, false))
	reattached, e := ProvisionGoalWorktree(ctx, data, loop)
	must(t, e)
	if reattached != first {
		t.Fatal(reattached, first)
	}
	after, e := wt.RevParse(ctx, "HEAD")
	must(t, e)
	if after != head {
		t.Fatal("reattachment discarded accumulated commit", head, after)
	}
}
