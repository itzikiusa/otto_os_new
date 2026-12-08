//go:build !otto_git_plugin_only

package daemon

import (
	"context"

	"otto/internal/filesystemhttp"
	"otto/internal/gitservice"
	"otto/internal/state"
)

// daemonIDEWorkspaceRepoLister bridges the installed Git repository store into
// filesystemhttp's WorkspaceRepoPathLister seam without coupling filesystemhttp
// to otto/internal/gitservice.
type daemonIDEWorkspaceRepoLister struct {
	store *gitservice.Store
}

func newDaemonIDEWorkspaceRepoLister(store *state.Store) filesystemhttp.WorkspaceRepoPathLister {
	if store == nil {
		return filesystemhttp.NewNeutralWorkspaceRepoPathLister()
	}
	return daemonIDEWorkspaceRepoLister{store: gitservice.NewStore(store)}
}

func (l daemonIDEWorkspaceRepoLister) ListWorkspaceRepoPaths(ctx context.Context, workspaceID string) ([]string, error) {
	if l.store == nil {
		return nil, nil
	}
	repos, err := l.store.ListRepos(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(repos))
	for i := range repos {
		paths = append(paths, repos[i].Path)
	}
	return paths, nil
}
