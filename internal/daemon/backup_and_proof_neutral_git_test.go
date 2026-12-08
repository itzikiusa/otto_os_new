package daemon

import (
	"context"
	"otto/internal/backup/archive"
	backupgit "otto/internal/backup/git"
	"otto/internal/backuphttp"
	"strings"
	"testing"
)

func TestBackupNeutralGitSyncFailsClosedWithoutMutatingArchiveHost(t *testing.T) {
	var host backupgit.Host = (*archive.Engine)(nil)
	neutral := backuphttp.NewNeutralGitSyncService(host)
	if neutral.Host() != host {
		t.Fatal("neutral git sync did not preserve archive host identity")
	}
	if _, err := neutral.RepoStatus(context.Background(), backupgit.RepoRequest{RepoPath: "/tmp/repo"}); err == nil || !strings.Contains(err.Error(), backuphttp.ErrGitSyncUnavailable.Error()) {
		t.Fatalf("expected neutral RepoStatus refusal, got %v", err)
	}
	if _, err := neutral.Sync(context.Background(), backupgit.SyncRequest{RepoPath: "/tmp/repo", Action: "push"}); err == nil || !strings.Contains(err.Error(), backuphttp.ErrGitSyncUnavailable.Error()) {
		t.Fatalf("expected neutral Sync refusal, got %v", err)
	}
}
