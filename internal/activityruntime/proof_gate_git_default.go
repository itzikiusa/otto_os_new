//go:build !otto_git_plugin_only

package activityruntime

import (
	"context"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/proof"
	"otto/internal/sessionmodel"
	"otto/internal/state"
)

var _ = sessionmodel.Session{}

type ProofGateOptions struct {
	Lifecycle   context.Context
	Store       *state.Store
	Proof       *proof.Service
	GitStore    *gitservice.Store
	GitHost     ProofGateGitHost
	Events      *events.Bus
	Environment []string
	GitOptions  gitservice.Options
}

type gitServiceProofGateHost struct {
	store   *gitservice.Store
	options gitservice.Options
}

func (o ProofGateOptions) resolveGitHost(ctx context.Context, env []string) ProofGateGitHost {
	if !nilProofGateGitHost(o.GitHost) {
		return o.GitHost
	}
	if o.GitStore == nil {
		return nil
	}
	opts := o.GitOptions
	opts.Lifecycle = ctx
	if opts.Environment == nil {
		opts.Environment = append([]string{}, env...)
	} else {
		opts.Environment = append([]string{}, opts.Environment...)
	}
	return gitServiceProofGateHost{store: o.GitStore, options: opts}
}

func (h gitServiceProofGateHost) UsesStore(store *state.Store) bool {
	return h.store != nil && h.store.UsesStore(store)
}

func (h gitServiceProofGateHost) ListWorkspaceRepos(ctx context.Context, workspaceID string) ([]ProofGateRepo, error) {
	repos, err := h.store.ListRepos(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]ProofGateRepo, 0, len(repos))
	for i := range repos {
		out = append(out, ProofGateRepo{ID: repos[i].ID, Path: repos[i].Path})
	}
	return out, nil
}

func (h gitServiceProofGateHost) OpenRepoReader(_ context.Context, cwd string) (proof.GitRepoReader, func()) {
	git := gitservice.New(cwd, h.options)
	return proof.WrapLocalGit(git), git.Close
}

func selectSessionRepo(repos []gitservice.Repo, cwd string) *string {
	out := make([]ProofGateRepo, len(repos))
	for i := range repos {
		out[i] = ProofGateRepo{ID: repos[i].ID, Path: repos[i].Path}
	}
	return selectSessionRepoPath(out, cwd)
}
