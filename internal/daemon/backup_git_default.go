//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	backupgit "otto/internal/backup/git"
	"otto/internal/backuphttp"
	"otto/internal/gitservice"
)

func newDaemonBackupGitSync(ctx context.Context, host backupgit.Host, env []string, gitBinary string) (*backupgit.Transport, backuphttp.GitSyncService, error) {
	tr, err := backupgit.New(host, gitservice.Options{Lifecycle: ctx, Environment: env, GitBinary: gitBinary})
	if err != nil {
		return nil, nil, err
	}
	return tr, tr, nil
}
