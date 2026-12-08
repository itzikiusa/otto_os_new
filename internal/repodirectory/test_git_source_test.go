package repodirectory

import (
	"context"
	"strings"

	"otto/internal/gitservice"
	"otto/internal/state"
)

type testGitRepoSource struct {
	store   *gitservice.Store
	options gitservice.Options
}

func newTestGitRepoSource(store *state.Store, opts gitservice.Options) RepoSource {
	return testGitRepoSource{store: gitservice.NewStore(store), options: opts}
}

func (s testGitRepoSource) ListAllRepos(ctx context.Context) ([]Repo, error) {
	rows, err := s.store.ListAllRepos(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Repo, 0, len(rows))
	for i := range rows {
		r := rows[i]
		out = append(out, Repo{
			ID:           r.ID,
			WorkspaceID:  r.WorkspaceID,
			Name:         r.Name,
			Path:         r.Path,
			RemoteURL:    r.RemoteURL,
			Provider:     r.Provider,
			GitAccountID: r.GitAccountID,
			Forge:        r.Forge,
		})
	}
	return out, nil
}

func (s testGitRepoSource) CheckoutToplevel(ctx context.Context, path string) (string, error) {
	local := gitservice.New(path, s.options)
	defer local.Close()
	return local.Toplevel(ctx)
}

func (s testGitRepoSource) CheckoutOriginURL(ctx context.Context, toplevel string) (string, error) {
	origin := gitservice.New(toplevel, s.options)
	defer origin.Close()
	remote, err := origin.RunRead(ctx, []string{"remote", "get-url", "origin"})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(remote), nil
}
