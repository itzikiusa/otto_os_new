//go:build !otto_git_plugin_only

package daemon

import (
	"otto/internal/gitservice"
	"otto/internal/state"
)

func newTestDaemonGitStore(store *state.Store) daemonGitStore {
	return gitservice.NewStore(store)
}

func newTestDaemonGitOptions(gitBinary string, env []string) daemonGitOptions {
	return gitservice.Options{GitBinary: gitBinary, Environment: env}
}
