//go:build otto_git_plugin_only

package daemon

import (
	"otto/internal/filesystemhttp"
	"otto/internal/state"
)

func newDaemonIDEWorkspaceRepoLister(*state.Store) filesystemhttp.WorkspaceRepoPathLister {
	return filesystemhttp.NewNeutralWorkspaceRepoPathLister()
}
