//go:build !otto_git_plugin_only

package daemon

import (
	"context"

	"otto/internal/gitservice"
	"otto/internal/mcphttp"
	"otto/internal/state"
)

// daemonMCPCapabilityGitHost bridges the installed Git store and LocalGit
// capability reader into mcphttp.CapabilityGitHost without importing gitservice
// in mcphttp or daemon/mcp.go.
type daemonMCPCapabilityGitHost struct {
	store   *gitservice.Store
	options gitservice.Options
}

func newDaemonMCPCapabilityGitHost(ctx context.Context, store *state.Store, gitBinary string, env []string) mcphttp.CapabilityGitHost {
	if store == nil {
		return mcphttp.NewNeutralCapabilityGitHost()
	}
	return daemonMCPCapabilityGitHost{
		store: gitservice.NewStore(store),
		options: gitservice.Options{
			Lifecycle:   ctx,
			GitBinary:   gitBinary,
			Environment: append([]string{}, env...),
		},
	}
}

func (h daemonMCPCapabilityGitHost) GetRepo(ctx context.Context, id string) (mcphttp.CapabilityRepo, error) {
	repo, err := h.store.GetRepo(ctx, id)
	if err != nil {
		return mcphttp.CapabilityRepo{}, err
	}
	return mcphttp.CapabilityRepo{
		ID:          repo.ID,
		WorkspaceID: repo.WorkspaceID,
		Name:        repo.Name,
		Path:        repo.Path,
	}, nil
}

func (h daemonMCPCapabilityGitHost) ReadCapabilityGit(ctx context.Context, path string, args []string) (string, error) {
	options := h.options
	options.Lifecycle = ctx
	g := gitservice.New(path, options)
	defer g.Close()
	return g.ReadMCPCapability(ctx, args)
}
