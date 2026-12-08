//go:build otto_git_plugin_only

package backupgit

import (
	"context"
	"otto/internal/backup/archive"
	"otto/internal/core"
)

// Transport is unavailable in otto_git_plugin_only builds; every operation fails
// closed with a typed conflict error while leaving backup archive/settings intact.
type Transport struct {
	host Host
}

func disabledBackupGitErr() error {
	return core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
}

func (t *Transport) Host() Host {
	if t == nil {
		return nil
	}
	return t.host
}

func (t *Transport) Close() error { return nil }

func (t *Transport) RepoStatus(context.Context, RepoRequest) (GitStatus, error) {
	return GitStatus{}, disabledBackupGitErr()
}
func (t *Transport) Preview(context.Context, RepoRequest) (*ExportPreview, error) {
	return nil, disabledBackupGitErr()
}
func (t *Transport) Export(context.Context, ExportRequest) (*ExportPreview, error) {
	return nil, disabledBackupGitErr()
}
func (t *Transport) Commit(context.Context, CommitRequest) (StatusResult, error) {
	return StatusResult{}, disabledBackupGitErr()
}
func (t *Transport) Sync(context.Context, SyncRequest) (StatusResult, error) {
	return StatusResult{}, disabledBackupGitErr()
}
func (t *Transport) RestorePreview(context.Context, RestoreRequest) (archive.RestorePreview, error) {
	return archive.RestorePreview{}, disabledBackupGitErr()
}
func (t *Transport) Restore(context.Context, RestoreRequest) (archive.RestoreResult, error) {
	return archive.RestoreResult{}, disabledBackupGitErr()
}
