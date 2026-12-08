//go:build !otto_git_plugin_only

package daemon

import (
	"otto/internal/findingagents"
	"otto/internal/gitservice"
	"otto/internal/sessionmanager"
	"otto/internal/state"
)

func newDaemonFindingNativeHostOptions(store *state.Store, manager *sessionmanager.Manager, runner findingagents.CommandRunner, gitOptions gitservice.Options, worktreeTemp string) findingagents.NativeHostOptions {
	return findingagents.NativeHostOptions{
		Store:           store,
		Manager:         manager,
		Runner:          runner,
		GitOptions:      gitOptions,
		WorktreeTempDir: worktreeTemp,
	}
}
