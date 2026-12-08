//go:build otto_git_plugin_only

package daemon

import "otto/internal/state"

func newTestDaemonGitStore(store *state.Store) daemonGitStore {
	return &neutralDaemonGitStore{store: store}
}

func newTestDaemonGitOptions(gitBinary string, env []string) daemonGitOptions {
	return neutralDaemonGitOptions{GitBinary: gitBinary, Environment: env}
}
