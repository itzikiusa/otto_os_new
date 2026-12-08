package backupgit

import (
	"context"
	"otto/internal/backup/archive"
)

type GitStatus struct {
	RepoPath string   `json:"repo_path"`
	Head     *string  `json:"head"`
	Branch   *string  `json:"branch"`
	Upstream *string  `json:"upstream"`
	Ahead    uint64   `json:"ahead"`
	Behind   uint64   `json:"behind"`
	Dirty    bool     `json:"dirty"`
	Remotes  []string `json:"remotes"`
}

type FileChange struct {
	Path   string `json:"path"`
	Action string `json:"action"`
	Bytes  uint   `json:"bytes"`
}

type ExportPreview struct {
	Token          string       `json:"token"`
	SnapshotDigest string       `json:"snapshot_digest"`
	Status         GitStatus    `json:"status"`
	Changes        []FileChange `json:"changes"`
	Excluded       []string     `json:"excluded"`
	Reconnect      []string     `json:"reconnect"`
}

// Host is the actual archive engine. The transport never selects archive rows,
// copies credentials, invents restore results, or closes this borrowed owner.
type Host interface {
	BuildSnapshot(context.Context, archive.SnapshotOptions) (archive.StateArchive, error)
	PreviewRestore(context.Context, archive.StateArchive, archive.ConflictPolicy) (archive.RestorePreview, error)
	RestoreSnapshot(context.Context, archive.StateArchive, archive.RestoreOptions) (archive.RestoreResult, error)
}

type RepoRequest struct {
	RepoPath string `json:"repo_path"`
}

type ExportRequest struct {
	RepoPath     string `json:"repo_path"`
	PreviewToken string `json:"preview_token"`
}

type CommitRequest struct {
	RepoPath       string  `json:"repo_path"`
	ExpectedHead   *string `json:"expected_head"`
	SnapshotDigest string  `json:"snapshot_digest"`
	Message        string  `json:"message"`
}

type SyncRequest struct {
	RepoPath     string  `json:"repo_path"`
	ExpectedHead *string `json:"expected_head"`
	Action       string  `json:"action"`
	Remote       string  `json:"remote"`
}

type RestoreRequest struct {
	RepoPath     string                 `json:"repo_path"`
	Conflicts    archive.ConflictPolicy `json:"conflicts"`
	PreviewToken string                 `json:"preview_token"`
	Confirm      bool                   `json:"confirm"`
}

type StatusResult struct {
	Status GitStatus `json:"status"`
}

// MutationAudit is supplied by the authenticated host. It runs only after a
// successful mutation, while the actual canonical repository lock is retained.
// The transport supplies its owned context rather than the disconnected caller.
type MutationAudit func(context.Context, string, string, any)
type mutationAuditKey struct{}

func WithMutationAudit(ctx context.Context, audit MutationAudit) context.Context {
	return context.WithValue(ctx, mutationAuditKey{}, audit)
}
