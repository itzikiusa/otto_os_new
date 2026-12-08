//go:build !otto_git_plugin_only

package backuphttp

import (
	"context"
	backupgit "otto/internal/backup/git"
	"otto/internal/gitservice"
	"path/filepath"
	"testing"
)

func newTestBackupGitSync(t *testing.T, ctx context.Context, host backupgit.Host) GitSyncService {
	t.Helper()
	git, e := backupgit.New(host, gitservice.Options{Lifecycle: ctx, GitBinary: filepath.Join(t.TempDir(), "fixture-no-git-execution"), Environment: []string{"PATH="}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { git.Close() })
	return git
}
