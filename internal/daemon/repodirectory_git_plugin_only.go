//go:build otto_git_plugin_only

package daemon

import (
	"context"

	"otto/internal/repodirectory"
	"otto/internal/state"
)

func newDaemonRepoDirectorySource(context.Context, *state.Store, []string) repodirectory.RepoSource {
	return repodirectory.NewNeutralRepoSource()
}
