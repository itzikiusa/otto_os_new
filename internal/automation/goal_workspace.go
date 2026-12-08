package automation

import (
	"context"
	"os"
	"path/filepath"
)

type GoalWorktree struct{ Branch, Path, Base string }

// ProvisionGoalWorktree follows goal_loop_workspace::provision_worktree. The
// recorded registered worktree is reused; an existing loop branch is attached
// without resetting it. Research mode creates ordinary private scratch only.
func ProvisionGoalWorktree(ctx context.Context, dataDir string, loop GoalLoop) (GoalWorktree, error) {
	path := filepath.Join(dataDir, "goal-loops", component(loop.ID), "work")
	if loop.Config.Mode == "research" {
		if e := os.MkdirAll(path, 0755); e != nil {
			return GoalWorktree{}, internal(e.Error())
		}
		return GoalWorktree{Path: path}, nil
	}
	git := automationGitHost().OpenWorktree(ctx, loop.RepoPath)
	defer git.Close()
	if loop.Branch != nil && loop.WorktreePath != nil && git.WorktreeExists(ctx, *loop.WorktreePath) {
		base := ""
		if loop.BaseCommit != nil {
			base = *loop.BaseCommit
		}
		return GoalWorktree{*loop.Branch, *loop.WorktreePath, base}, nil
	}
	branch := "goal-loop/" + loop.ID
	if git.WorktreeExists(ctx, path) {
		return GoalWorktree{}, internal("goal-loop worktree path already registered (refusing to reuse): " + path)
	}
	_ = os.MkdirAll(filepath.Dir(path), 0755)
	if git.BranchExists(ctx, branch) {
		if e := git.WorktreeAttach(ctx, path, branch); e != nil {
			return GoalWorktree{}, internal("re-attach goal-loop worktree: " + e.Error())
		}
		base := branch
		if loop.BaseCommit != nil {
			base = *loop.BaseCommit
		}
		return GoalWorktree{branch, path, base}, nil
	}
	base, e := git.RevParse(ctx, "HEAD")
	if e != nil {
		base, e = git.CurrentBranch(ctx)
		if e != nil {
			base = "HEAD"
		}
	}
	// Preserve the actual source LocalGit.worktree_add call, including that
	// helper's flags. Branch-existence checks above are the source boundary;
	// its module comment is not a separate stronger atomic create contract.
	if e := git.WorktreeAdd(ctx, path, branch, base); e != nil {
		return GoalWorktree{}, internal("create goal-loop worktree: " + e.Error())
	}
	return GoalWorktree{branch, path, base}, nil
}
