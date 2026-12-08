//go:build !otto_git_plugin_only

package proofhttp

import (
	"context"
	"otto/internal/auth"
	"otto/internal/gitservice"
	"otto/internal/proof"
	"otto/internal/state"
)

type defaultProofGitHost struct {
	store   *state.Store
	secrets SecretReader
}

func defaultGitHost(store *state.Store, secrets SecretReader) GitHost {
	return defaultProofGitHost{store: store, secrets: secrets}
}

func (h defaultProofGitHost) ListWorkspaceRepos(ctx context.Context, workspaceID string) ([]GitRepoRef, error) {
	repos, err := gitservice.NewStore(h.store).ListRepos(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]GitRepoRef, 0, len(repos))
	for i := range repos {
		out = append(out, GitRepoRef{ID: repos[i].ID, WorkspaceID: repos[i].WorkspaceID, Path: repos[i].Path})
	}
	return out, nil
}

func (h defaultProofGitHost) GetRepo(ctx context.Context, repoID string) (GitRepoRef, error) {
	repo, err := gitservice.NewStore(h.store).GetRepo(ctx, repoID)
	if err != nil {
		return GitRepoRef{}, err
	}
	return GitRepoRef{ID: repo.ID, WorkspaceID: repo.WorkspaceID, Path: repo.Path}, nil
}

func (h defaultProofGitHost) OpenRepoReader(ctx context.Context, cwd string, personInitiated bool) (proof.GitRepoReader, func(), error) {
	git := gitservice.New(cwd, gitservice.Options{Lifecycle: ctx, PersonInitiated: personInitiated})
	return proof.WrapLocalGit(git), git.Close, nil
}

func (h defaultProofGitHost) FetchPRCIStatus(ctx context.Context, a auth.Context, repoID string, prNumber uint64, personInitiated bool, canEditWorkspace func(context.Context, auth.Context, string) error) (proof.CISummary, error) {
	store := gitservice.NewStore(h.store)
	repo, err := store.GetRepo(ctx, repoID)
	if err != nil {
		return proof.CISummary{}, err
	}
	provider, remote, _, err := gitservice.ResolveProviderContext(ctx, a, repo, gitservice.ProviderContextOptions{
		Store:   store,
		Secrets: h.secrets,
		RefreshRemote: func(ctx context.Context, repo gitservice.Repo) (gitservice.Repo, error) {
			git := gitservice.New(repo.Path, gitservice.Options{Lifecycle: ctx, PersonInitiated: personInitiated})
			defer git.Close()
			return gitservice.RefreshRepoRemote(ctx, store, repo, git.RemoteURL(ctx))
		},
		CanEditWorkspace: canEditWorkspace,
	})
	if err != nil {
		return proof.CISummary{}, err
	}
	ci := provider.CIStatus(ctx, remote, prNumber)
	return proof.CISummary{State: ci.State, Total: ci.Total, Passed: ci.Passed, Failed: ci.Failed, URL: ci.URL}, nil
}
