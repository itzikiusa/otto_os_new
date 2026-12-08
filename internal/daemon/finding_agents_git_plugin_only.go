//go:build otto_git_plugin_only

package daemon

import (
	"otto/internal/findingagents"
	"otto/internal/sessionmanager"
	"otto/internal/state"
)

func newDaemonFindingNativeHostOptions(store *state.Store, manager *sessionmanager.Manager, runner findingagents.CommandRunner, gitOptions daemonGitOptions, worktreeTemp string) findingagents.NativeHostOptions {
	return findingagents.NativeHostOptions{
		Store:           store,
		Manager:         manager,
		Runner:          runner,
		GitBinary:       gitOptions.GitBinary,
		WorktreeTempDir: worktreeTemp,
	}
}
