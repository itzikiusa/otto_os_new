//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	"strings"

	"otto/internal/gitservice"
	"otto/internal/repodirectory"
	"otto/internal/state"
)

type daemonRepoDirectorySource struct {
	store   *gitservice.Store
	options gitservice.Options
}

func newDaemonRepoDirectorySource(ctx context.Context, store *state.Store, env []string) repodirectory.RepoSource {
	if store == nil {
		return repodirectory.NewNeutralRepoSource()
	}
	return daemonRepoDirectorySource{
		store:   gitservice.NewStore(store),
		options: gitservice.Options{Lifecycle: ctx, Environment: append([]string{}, env...)},
	}
}

func (s daemonRepoDirectorySource) ListAllRepos(ctx context.Context) ([]repodirectory.Repo, error) {
	rows, err := s.store.ListAllRepos(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]repodirectory.Repo, 0, len(rows))
	for i := range rows {
		r := rows[i]
		out = append(out, repodirectory.Repo{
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

func (s daemonRepoDirectorySource) CheckoutToplevel(ctx context.Context, path string) (string, error) {
	opts := s.options
	if opts.Lifecycle == nil {
		opts.Lifecycle = ctx
	}
	local := gitservice.New(path, opts)
	defer local.Close()
	return local.Toplevel(ctx)
}

func (s daemonRepoDirectorySource) CheckoutOriginURL(ctx context.Context, toplevel string) (string, error) {
	opts := s.options
	if opts.Lifecycle == nil {
		opts.Lifecycle = ctx
	}
	origin := gitservice.New(toplevel, opts)
	defer origin.Close()
	remote, err := origin.RunRead(ctx, []string{"remote", "get-url", "origin"})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(remote), nil
}
