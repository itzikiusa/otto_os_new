//go:build !otto_git_plugin_only

package findingagents

import (
	"context"
	"otto/internal/gitservice"
	"otto/internal/sessionmanager"
	"otto/internal/state"
)

type NativeHostOptions struct {
	Store               *state.Store
	Manager             *sessionmanager.Manager
	Runner              CommandRunner
	GitOptions          gitservice.Options
	GitBinary           string
	WorktreeProvisioner WorktreeProvisioner
	// Raw captured source temp root for persistent finding worktrees, separately
	// from the executor's private capture directory. Never remove these trees.
	WorktreeTempDir string
}

func (o *NativeHostOptions) normalizeGit() {
	o.GitOptions.Environment = append([]string(nil), o.GitOptions.Environment...)
}

func (o NativeHostOptions) gitBinary() string {
	if o.GitBinary != "" {
		return o.GitBinary
	}
	if o.GitOptions.GitBinary != "" {
		return o.GitOptions.GitBinary
	}
	return "git"
}

func (o NativeHostOptions) provisionWorktree(ctx context.Context, repo, wt, branch string) (string, error) {
	if o.WorktreeProvisioner != nil {
		return o.WorktreeProvisioner(ctx, repo, wt, branch)
	}
	options := o.GitOptions
	options.Lifecycle = ctx
	git := gitservice.New(repo, options)
	defer git.Close()
	base, e := git.RevParse(ctx, "HEAD")
	if e != nil {
		base = "HEAD"
	}
	if _, e = git.WorktreeAddIfAbsent(ctx, wt, branch, base); e != nil {
		return "", e
	}
	return base, nil
}

type gitStoreRepoLookup struct {
	store *gitservice.Store
}

func defaultRepoLookup(store *state.Store) RepoLookup {
	return &gitStoreRepoLookup{store: gitservice.NewStore(store)}
}

func (l *gitStoreRepoLookup) GetRepo(ctx context.Context, id string) (RepoRef, error) {
	repo, err := l.store.GetRepo(ctx, id)
	if err != nil {
		return RepoRef{}, err
	}
	return RepoRef{ID: repo.ID, Path: repo.Path}, nil
}
