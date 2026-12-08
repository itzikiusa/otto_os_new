package runwithotto

import (
	"context"
	"otto/internal/core"
	"otto/internal/proof"
	"reflect"
)

// SecretReader matches gitservice.SecretReader and secrets.SecretStore without
// importing otto/internal/gitservice.
type SecretReader interface {
	Get(string) (string, bool, error)
}

type WorktreeStatus struct {
	Branch             string
	UntrackedTruncated bool
	OpInProgress       *string
	Changes            []FileChange
}

type RemotePRComment struct {
	Author string
	Body   string
}

type RemotePR struct {
	Number        uint64
	Title         string
	DescriptionMD string
	URL           string
	Comments      []RemotePRComment
}

type RemoteIssue struct {
	Number uint64
	Title  string
	Body   string
	URL    string
}

// RunGitHost decouples Run with Otto from otto/internal/gitservice.
type RunGitHost interface {
	GetRepo(ctx context.Context, id string) (RepoRef, error)
	ListRepos(ctx context.Context, workspaceID string) ([]RepoRef, error)
	CurrentOrDefaultBranch(ctx context.Context, repoPath string) *string
	BranchOrWorktreeExists(ctx context.Context, repoPath, branch, worktree string) bool
	RevParse(ctx context.Context, repoPath, reference string) (string, error)
	WorktreeAddIfAbsent(ctx context.Context, repoPath, path, branch, base string) error
	WorktreeAttach(ctx context.Context, repoPath, path, branch string) error
	WorktreeRemove(ctx context.Context, repoPath, worktreePath string) error
	RepoStatus(ctx context.Context, worktreePath string) (WorktreeStatus, error)
	OpenProofGitReader(worktreePath string) (proof.GitRepoReader, func())
	PushBestEffort(ctx context.Context, worktreePath string, repo RepoRef)
	PushRevision(ctx context.Context, worktreePath, revision, branch string, repo RepoRef) error
	CreatePR(ctx context.Context, repo RepoRef, draft CreatePRRequest) (PRSummary, error)
	GetPR(ctx context.Context, repo RepoRef, ref string) (RemotePR, error)
	GetIssue(ctx context.Context, repo RepoRef, ref string) (RemoteIssue, error)
}

func nilRunGitHost(h RunGitHost) bool {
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

func gitDisabledError() error {
	return core.Error{Kind: core.Conflict, Detail: "built-in git is disabled"}
}

type neutralRunGitHost struct{}

// NewNeutralRunGitHost fails closed on all Git operations when built-in Git is disabled.
func NewNeutralRunGitHost() RunGitHost { return neutralRunGitHost{} }

func (neutralRunGitHost) GetRepo(context.Context, string) (RepoRef, error) {
	return RepoRef{}, gitDisabledError()
}
func (neutralRunGitHost) ListRepos(context.Context, string) ([]RepoRef, error) {
	return nil, gitDisabledError()
}
func (neutralRunGitHost) CurrentOrDefaultBranch(context.Context, string) *string { return nil }
func (neutralRunGitHost) BranchOrWorktreeExists(context.Context, string, string, string) bool {
	return false
}
func (neutralRunGitHost) RevParse(context.Context, string, string) (string, error) {
	return "", gitDisabledError()
}
func (neutralRunGitHost) WorktreeAddIfAbsent(context.Context, string, string, string, string) error {
	return gitDisabledError()
}
func (neutralRunGitHost) WorktreeAttach(context.Context, string, string, string) error {
	return gitDisabledError()
}
func (neutralRunGitHost) WorktreeRemove(context.Context, string, string) error {
	return gitDisabledError()
}
func (neutralRunGitHost) RepoStatus(context.Context, string) (WorktreeStatus, error) {
	return WorktreeStatus{}, gitDisabledError()
}
func (neutralRunGitHost) OpenProofGitReader(string) (proof.GitRepoReader, func()) { return nil, nil }
func (neutralRunGitHost) PushBestEffort(context.Context, string, RepoRef)         {}
func (neutralRunGitHost) PushRevision(context.Context, string, string, string, RepoRef) error {
	return gitDisabledError()
}
func (neutralRunGitHost) CreatePR(context.Context, RepoRef, CreatePRRequest) (PRSummary, error) {
	return PRSummary{}, gitDisabledError()
}
func (neutralRunGitHost) GetPR(context.Context, RepoRef, string) (RemotePR, error) {
	return RemotePR{}, gitDisabledError()
}
func (neutralRunGitHost) GetIssue(context.Context, RepoRef, string) (RemoteIssue, error) {
	return RemoteIssue{}, gitDisabledError()
}
