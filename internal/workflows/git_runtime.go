package workflows

import (
	"context"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/prdraft"
	"otto/internal/state"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
)

// WorkflowGitRepo is the narrow repository projection needed by workflow
// admission, cleanup, review-target resolution, and PR execution without
// importing otto/internal/gitservice.
type WorkflowGitRepo struct {
	ID          string
	WorkspaceID string
	Name        string
	Path        string
}

type WorkflowCreatePRRequest struct {
	Title         string
	Description   string
	SourceBranch  string
	TargetBranch  string
	AllowUnproven bool
}

type WorkflowCreatedPR struct {
	Number uint64
	URL    string
}

// WorkflowPushHandle carries an already-authorized push credential handle so
// workflow nodes never inspect transport secrets or gitservice credential types.
type WorkflowPushHandle interface {
	Push(ctx context.Context, worktree WorkflowGitWorktree) error
}

// WorkflowGitWorktree narrows local worktree operations used by workflow
// admission, cleanup, and git_pr nodes.
type WorkflowGitWorktree interface {
	prdraft.RepoReader
	Close()
	WorktreeForBranch(ctx context.Context, branch string) *string
	DefaultBranch(ctx context.Context) *string
	RevParse(ctx context.Context, reference string) (string, error)
	RunAutomation(ctx context.Context, args []string, isRemote bool) (string, error)
	WorktreeAddIfAbsent(ctx context.Context, path, branch, base string) (bool, error)
	RunRead(ctx context.Context, args []string) (string, error)
	WorktreeExists(ctx context.Context, path string) bool
	CommitAllIfDirty(ctx context.Context, message string) (*string, error)
	WorktreeRemoveChecked(ctx context.Context, path string, force bool) error
	OriginBranchExists(ctx context.Context, branch string) bool
	DeleteBranch(ctx context.Context, name string, force bool) error
	WorktreeHooksSkipped(ctx context.Context) bool
}

// GitExecutionHost decouples the workflow engine from otto/internal/gitservice
// while keeping WorkflowGitHost backward-compatible in default builds.
type GitExecutionHost interface {
	UsesStore(db *state.Store) bool
	Validate() error
	GetRepo(ctx context.Context, id string) (WorkflowGitRepo, error)
	ListRepos(ctx context.Context, workspaceID string) ([]WorkflowGitRepo, error)
	ListAllRepos(ctx context.Context) ([]WorkflowGitRepo, error)
	OpenWorktree(ctx context.Context, path string) WorkflowGitWorktree
	AuthorizePush(ctx context.Context, user identity.User, repoID string) (WorkflowPushHandle, error)
	CreatePR(ctx context.Context, user identity.User, repoID string, req WorkflowCreatePRRequest) (WorkflowCreatedPR, error)
}

type neutralGitExecutionHost struct{}

// NeutralGitExecutionHost fails closed with typed conflict errors when built-in
// Git is not installed, without importing otto/internal/gitservice.
func NeutralGitExecutionHost() GitExecutionHost { return neutralGitExecutionHost{} }

func (neutralGitExecutionHost) UsesStore(*state.Store) bool { return false }
func (neutralGitExecutionHost) Validate() error {
	return core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
}
func (neutralGitExecutionHost) GetRepo(context.Context, string) (WorkflowGitRepo, error) {
	return WorkflowGitRepo{}, core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
}
func (neutralGitExecutionHost) ListRepos(context.Context, string) ([]WorkflowGitRepo, error) {
	return nil, core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
}
func (neutralGitExecutionHost) ListAllRepos(context.Context) ([]WorkflowGitRepo, error) {
	return nil, core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
}
func (neutralGitExecutionHost) OpenWorktree(context.Context, string) WorkflowGitWorktree { return nil }
func (neutralGitExecutionHost) AuthorizePush(context.Context, identity.User, string) (WorkflowPushHandle, error) {
	return nil, core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
}
func (neutralGitExecutionHost) CreatePR(context.Context, identity.User, string, WorkflowCreatePRRequest) (WorkflowCreatedPR, error) {
	return WorkflowCreatedPR{}, core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
}

func canonicalWorkflowPath(path string) string {
	if resolved, e := filepath.EvalSymlinks(path); e == nil {
		return resolved
	}
	return path
}

func matchWorkflowGitRepoPath(rows []WorkflowGitRepo, path string) *WorkflowGitRepo {
	target := canonicalWorkflowPath(path)
	var best *WorkflowGitRepo
	for i := range rows {
		r := rows[i]
		candidate := canonicalWorkflowPath(r.Path)
		if !transcript.PathStartsWith(target, candidate) {
			continue
		}
		if best == nil || transcript.PathStartsWith(candidate, canonicalWorkflowPath(best.Path)) && !transcript.PathEqual(candidate, canonicalWorkflowPath(best.Path)) {
			copy := r
			best = &copy
		}
	}
	return best
}

func workflowMainWorktree(ctx context.Context, h GitExecutionHost, path string) (string, error) {
	if nilInterface(h) {
		return "", core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
	}
	git := h.OpenWorktree(ctx, path)
	if nilInterface(git) {
		return "", core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
	}
	defer git.Close()
	common, e := git.RunRead(ctx, []string{"rev-parse", "--path-format=absolute", "--git-common-dir"})
	if e != nil {
		return "", e
	}
	parent := transcript.ParentPath(strings.TrimSpace(common))
	if parent == nil {
		return "", invalid("Git common directory has no parent")
	}
	return *parent, nil
}

func resolveWorkflowRepoPath(ctx context.Context, h GitExecutionHost, workspace, path, home string) *string {
	if nilInterface(h) {
		return nil
	}
	rows, e := h.ListAllRepos(ctx)
	if e != nil {
		return nil
	}
	expanded := expandAgentTilde(path, home)
	if repo := matchWorkflowGitRepoPath(rows, expanded); repo != nil {
		return &repo.ID
	}
	if main, e := workflowMainWorktree(ctx, h, expanded); e == nil {
		if repo := matchWorkflowGitRepoPath(rows, main); repo != nil {
			return &repo.ID
		}
	}
	if repos, e := h.ListRepos(ctx, workspace); e == nil && len(repos) == 1 {
		return &repos[0].ID
	}
	return nil
}

// A textual path inequality is insufficient: symlinks and nested directories
// can refer to the user's main checkout. Sweep only a verified linked worktree
// whose common repository is the registered main repository.
func workflowDedicatedWorktree(ctx context.Context, h GitExecutionHost, repo WorkflowGitRepo, path string) bool {
	if nilInterface(h) {
		return false
	}
	candidate := canonicalWorkflowPath(path)
	if transcript.PathEqual(candidate, canonicalWorkflowPath(repo.Path)) {
		return false
	}
	main, e := workflowMainWorktree(ctx, h, path)
	if e != nil || !transcript.PathEqual(canonicalWorkflowPath(main), canonicalWorkflowPath(repo.Path)) {
		return false
	}
	git := h.OpenWorktree(ctx, path)
	if nilInterface(git) {
		return false
	}
	defer git.Close()
	top, e := git.RunRead(ctx, []string{"rev-parse", "--show-toplevel"})
	return e == nil && transcript.PathEqual(canonicalWorkflowPath(strings.TrimSpace(top)), candidate)
}
