//go:build !otto_git_plugin_only

package skillevalscore

import (
	"context"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/proof"
	"otto/internal/skillrepo"
	"otto/internal/state"
)

type Options struct {
	Store      *state.Store
	Evals      *skillrepo.EvalsRepo
	Proof      *proof.Service
	Git        *gitservice.Store
	GitHost    GitHost
	Events     *events.Bus
	GitOptions gitservice.Options
}

type gitServiceHost struct {
	store   *gitservice.Store
	options gitservice.Options
}

func (o Options) resolveGitHost() GitHost {
	if !nilGitHost(o.GitHost) {
		return o.GitHost
	}
	if o.Git == nil {
		return nil
	}
	return gitServiceHost{store: o.Git, options: o.GitOptions}
}

func (h gitServiceHost) UsesStore(store *state.Store) bool {
	return h.store != nil && h.store.UsesStore(store)
}

func (h gitServiceHost) ResolveRepoForCWD(ctx context.Context, workspaceID, cwd string) (*string, error) {
	return h.store.ResolveRepoForCWD(ctx, workspaceID, cwd)
}

func (h gitServiceHost) OpenRepoReader(ctx context.Context, cwd string) (proof.GitRepoReader, func()) {
	opts := h.options
	opts.Lifecycle = ctx
	git := gitservice.New(cwd, opts)
	return proof.WrapLocalGit(git), git.Close
}
