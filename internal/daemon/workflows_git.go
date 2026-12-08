//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	"otto/internal/gitservice"
	"otto/internal/workflowhttp"
)

type daemonWorkflowRepoLocator struct {
	store   *gitservice.Store
	options gitservice.Options
}

// newWorkflowRepoLocator adapts the default daemon gitservice store + local
// options onto workflowhttp.RepoLocator so workflowhttp does not import
// internal/gitservice directly.
func newWorkflowRepoLocator(store *gitservice.Store, options gitservice.Options) workflowhttp.RepoLocator {
	if store == nil {
		return nil
	}
	options.Environment = append([]string(nil), options.Environment...)
	return &daemonWorkflowRepoLocator{store: store, options: options}
}

func (l *daemonWorkflowRepoLocator) ListAllRepos(ctx context.Context) ([]workflowhttp.RepoRef, error) {
	rows, err := l.store.ListAllRepos(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]workflowhttp.RepoRef, len(rows))
	for i := range rows {
		out[i] = workflowhttp.RepoRef{ID: rows[i].ID, Name: rows[i].Name, Path: rows[i].Path}
	}
	return out, nil
}

func (l *daemonWorkflowRepoLocator) CommonDir(ctx context.Context, path string) (string, error) {
	local := gitservice.New(path, l.options)
	defer local.Close()
	return local.RunRead(ctx, []string{"rev-parse", "--path-format=absolute", "--git-common-dir"})
}

func newDaemonWorkflowRepoLocator(options workflowHostOptions) workflowhttp.RepoLocator {
	return newWorkflowRepoLocator(options.Git, options.GitOptions)
}
