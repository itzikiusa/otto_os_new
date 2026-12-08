package backuphttp

import (
	"context"
	"errors"
	"otto/internal/backup/archive"
	backupgit "otto/internal/backup/git"
	"otto/internal/core"
)

// GitSyncService isolates optional Git-backed state sync routes (/api/v1/state/git/*)
// from non-Git settings, SQLite backup, archive, and connection export routes.
type GitSyncService interface {
	Host() backupgit.Host
	RepoStatus(context.Context, backupgit.RepoRequest) (backupgit.GitStatus, error)
	Preview(context.Context, backupgit.RepoRequest) (*backupgit.ExportPreview, error)
	Export(context.Context, backupgit.ExportRequest) (*backupgit.ExportPreview, error)
	Commit(context.Context, backupgit.CommitRequest) (backupgit.StatusResult, error)
	Sync(context.Context, backupgit.SyncRequest) (backupgit.StatusResult, error)
	RestorePreview(context.Context, backupgit.RestoreRequest) (archive.RestorePreview, error)
	Restore(context.Context, backupgit.RestoreRequest) (archive.RestoreResult, error)
}

// ErrGitSyncUnavailable is returned for /api/v1/state/git/* in neutral/no-Git mode.
var ErrGitSyncUnavailable = errors.New("git backup sync unavailable in neutral mode")

type neutralGitSyncService struct {
	host backupgit.Host
}

// NewNeutralGitSyncService binds to the archive host and fails closed on all
// /api/v1/state/git/* routes while leaving local archive/settings/SQLite backup active.
func NewNeutralGitSyncService(host backupgit.Host) GitSyncService {
	return &neutralGitSyncService{host: host}
}

func (n *neutralGitSyncService) Host() backupgit.Host { return n.host }
func neutralSyncErr() error {
	return core.Error{Kind: core.Invalid, Detail: ErrGitSyncUnavailable.Error()}
}
func (n *neutralGitSyncService) RepoStatus(context.Context, backupgit.RepoRequest) (backupgit.GitStatus, error) {
	return backupgit.GitStatus{}, neutralSyncErr()
}
func (n *neutralGitSyncService) Preview(context.Context, backupgit.RepoRequest) (*backupgit.ExportPreview, error) {
	return nil, neutralSyncErr()
}
func (n *neutralGitSyncService) Export(context.Context, backupgit.ExportRequest) (*backupgit.ExportPreview, error) {
	return nil, neutralSyncErr()
}
func (n *neutralGitSyncService) Commit(context.Context, backupgit.CommitRequest) (backupgit.StatusResult, error) {
	return backupgit.StatusResult{}, neutralSyncErr()
}
func (n *neutralGitSyncService) Sync(context.Context, backupgit.SyncRequest) (backupgit.StatusResult, error) {
	return backupgit.StatusResult{}, neutralSyncErr()
}
func (n *neutralGitSyncService) RestorePreview(context.Context, backupgit.RestoreRequest) (archive.RestorePreview, error) {
	return archive.RestorePreview{}, neutralSyncErr()
}
func (n *neutralGitSyncService) Restore(context.Context, backupgit.RestoreRequest) (archive.RestoreResult, error) {
	return archive.RestoreResult{}, neutralSyncErr()
}

var _ GitSyncService = (*backupgit.Transport)(nil)
var _ backupgit.Host = (*archive.Engine)(nil)
