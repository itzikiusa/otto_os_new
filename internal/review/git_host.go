package review

import (
	"context"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/prdraft"
	"reflect"
)

// SecretReader matches gitservice.SecretReader and secrets.SecretStore without
// importing otto/internal/gitservice.
type SecretReader interface {
	Get(string) (string, bool, error)
}

type PRDiffAndMeta struct {
	Diff         DiffResponse
	SourceBranch *string
	TargetBranch *string
	HeadSHA      *string
	HasDetail    bool
	DetailErr    error
}

type PRReadinessFacts struct {
	CIStatus     *string
	Approvals    uint64
	Mergeable    *bool
	SourceBranch string
	TargetBranch string
}

// ReviewGitHost decouples the review runtime and HTTP handlers from otto/internal/gitservice.
type ReviewGitHost interface {
	GetRepo(ctx context.Context, id string) (RepoRef, error)
	RevParseHead(ctx context.Context, path string) (string, error)
	ResolveBase(ctx context.Context, path string, want *string) (ResolvedBase, error)
	ReviewDiffText(ctx context.Context, path, diffRef string) (string, error)
	CurrentBranch(ctx context.Context, path string) (string, error)
	StagedDiffTextCapped(ctx context.Context, path string, maxBytes int) (string, bool, error)
	DiffTextCapped(ctx context.Context, path string, base *string, maxBytes int) (string, bool, error)
	OpenPRDraftReader(path string) (prdraft.RepoReader, func(), error)
	LocalBranchFacts(ctx context.Context, repoPath, source, target string) (*uint64, string)
	FetchPRDiffAndMeta(ctx context.Context, caller auth.Context, repo RepoRef, pr uint64, services PRServices) (PRDiffAndMeta, error)
	FetchPRReadiness(ctx context.Context, caller auth.Context, repo RepoRef, pr uint64, services PRServices) (PRReadinessFacts, error)
	PostPRComment(ctx context.Context, caller auth.Context, repo RepoRef, pr uint64, comment Comment, services PRServices) bool
	MaterializePRWorktreeForRepo(ctx context.Context, repo RepoRef, temp, id string, pr uint64, source, head *string, suffix string, services PRServices) *PRWorktree
	MaterializeLocalRetryWorktree(ctx context.Context, repoPath, path, branch, head string) bool
	TeardownPRWorktreeForRepo(ctx context.Context, repoPath string, wt PRWorktree)
}

func nilReviewGitHost(h ReviewGitHost) bool {
	if h == nil {
		return true
	}
	v := reflect.ValueOf(h)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return v.IsNil()
	}
	return false
}

func reviewGitDisabledError() error {
	return core.Error{Kind: core.Conflict, Detail: "built-in git is disabled"}
}

type neutralReviewGitHost struct{}

// NewNeutralReviewGitHost fails closed on all Git operations when built-in Git is disabled.
func NewNeutralReviewGitHost() ReviewGitHost { return neutralReviewGitHost{} }

func (neutralReviewGitHost) GetRepo(context.Context, string) (RepoRef, error) {
	return RepoRef{}, reviewGitDisabledError()
}
func (neutralReviewGitHost) RevParseHead(context.Context, string) (string, error) {
	return "", reviewGitDisabledError()
}
func (neutralReviewGitHost) ResolveBase(context.Context, string, *string) (ResolvedBase, error) {
	return ResolvedBase{}, reviewGitDisabledError()
}
func (neutralReviewGitHost) ReviewDiffText(context.Context, string, string) (string, error) {
	return "", reviewGitDisabledError()
}
func (neutralReviewGitHost) CurrentBranch(context.Context, string) (string, error) {
	return "", reviewGitDisabledError()
}
func (neutralReviewGitHost) StagedDiffTextCapped(context.Context, string, int) (string, bool, error) {
	return "", false, reviewGitDisabledError()
}
func (neutralReviewGitHost) DiffTextCapped(context.Context, string, *string, int) (string, bool, error) {
	return "", false, reviewGitDisabledError()
}
func (neutralReviewGitHost) OpenPRDraftReader(string) (prdraft.RepoReader, func(), error) {
	return nil, nil, reviewGitDisabledError()
}
func (neutralReviewGitHost) LocalBranchFacts(context.Context, string, string, string) (*uint64, string) {
	return nil, "unknown"
}
func (neutralReviewGitHost) FetchPRDiffAndMeta(context.Context, auth.Context, RepoRef, uint64, PRServices) (PRDiffAndMeta, error) {
	return PRDiffAndMeta{}, reviewGitDisabledError()
}
func (neutralReviewGitHost) FetchPRReadiness(context.Context, auth.Context, RepoRef, uint64, PRServices) (PRReadinessFacts, error) {
	return PRReadinessFacts{}, reviewGitDisabledError()
}
func (neutralReviewGitHost) PostPRComment(context.Context, auth.Context, RepoRef, uint64, Comment, PRServices) bool {
	return false
}
func (neutralReviewGitHost) MaterializePRWorktreeForRepo(context.Context, RepoRef, string, string, uint64, *string, *string, string, PRServices) *PRWorktree {
	return nil
}
func (neutralReviewGitHost) MaterializeLocalRetryWorktree(context.Context, string, string, string, string) bool {
	return false
}
func (neutralReviewGitHost) TeardownPRWorktreeForRepo(context.Context, string, PRWorktree) {}
