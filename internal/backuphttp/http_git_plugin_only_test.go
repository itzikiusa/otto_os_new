//go:build otto_git_plugin_only

package backuphttp

import (
	"context"
	backupgit "otto/internal/backup/git"
	"testing"
)

func newTestBackupGitSync(t *testing.T, _ context.Context, host backupgit.Host) GitSyncService {
	t.Helper()
	return NewNeutralGitSyncService(host)
}
