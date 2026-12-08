//go:build otto_git_plugin_only

package daemon

import (
	"context"
	backupgit "otto/internal/backup/git"
	"otto/internal/backuphttp"
)

func newDaemonBackupGitSync(_ context.Context, host backupgit.Host, _ []string, _ string) (*backupgit.Transport, backuphttp.GitSyncService, error) {
	return nil, backuphttp.NewNeutralGitSyncService(host), nil
}
