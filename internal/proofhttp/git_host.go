package proofhttp

import (
	"context"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/proof"
)

// SecretReader matches secrets.SecretStore and gitservice.SecretReader without
// coupling proofhttp to otto/internal/gitservice.
type SecretReader interface {
	Get(key string) (string, bool, error)
}

// GitRepoRef is the minimal repository projection needed by proofhttp.
type GitRepoRef struct {
	ID          string
	WorkspaceID string
	Path        string
}

// GitHost isolates all repository, local-git, and forge CI reads used by proofhttp.
type GitHost interface {
	ListWorkspaceRepos(ctx context.Context, workspaceID string) ([]GitRepoRef, error)
	GetRepo(ctx context.Context, repoID string) (GitRepoRef, error)
	OpenRepoReader(ctx context.Context, cwd string, personInitiated bool) (proof.GitRepoReader, func(), error)
	FetchPRCIStatus(ctx context.Context, a auth.Context, repoID string, prNumber uint64, personInitiated bool, canEditWorkspace func(context.Context, auth.Context, string) error) (proof.CISummary, error)
}

type neutralGitHost struct{}

// NewNeutralGitHost fails closed on Git-dependent proof endpoints while keeping
// non-Git proof pack/artifact/snapshot/report routes and workspace-root CWD checks intact.
func NewNeutralGitHost() GitHost { return neutralGitHost{} }

func (neutralGitHost) ListWorkspaceRepos(context.Context, string) ([]GitRepoRef, error) {
	return nil, nil
}
func (neutralGitHost) GetRepo(context.Context, string) (GitRepoRef, error) {
	return GitRepoRef{}, core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
}
func (neutralGitHost) OpenRepoReader(context.Context, string, bool) (proof.GitRepoReader, func(), error) {
	return nil, nil, core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
}
func (neutralGitHost) FetchPRCIStatus(context.Context, auth.Context, string, uint64, bool, func(context.Context, auth.Context, string) error) (proof.CISummary, error) {
	return proof.CISummary{}, core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
}
