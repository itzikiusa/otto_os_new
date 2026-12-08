//go:build otto_git_plugin_only

package findingagents

import (
	"context"
	"otto/internal/core"
	"otto/internal/sessionmanager"
	"otto/internal/state"
)

type NativeHostOptions struct {
	Store               *state.Store
	Manager             *sessionmanager.Manager
	Runner              CommandRunner
	GitBinary           string
	WorktreeProvisioner WorktreeProvisioner
	// Raw captured source temp root for persistent finding worktrees, separately
	// from the executor's private capture directory. Never remove these trees.
	WorktreeTempDir string
}

func (*NativeHostOptions) normalizeGit() {}

func (o NativeHostOptions) gitBinary() string {
	if o.GitBinary != "" {
		return o.GitBinary
	}
	return "git"
}

func (o NativeHostOptions) provisionWorktree(ctx context.Context, repo, wt, branch string) (string, error) {
	if o.WorktreeProvisioner != nil {
		return o.WorktreeProvisioner(ctx, repo, wt, branch)
	}
	return "", core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
}

func defaultRepoLookup(*state.Store) RepoLookup {
	return NewNeutralRepoLookup()
}
