//go:build !otto_git_plugin_only

package runwithotto

import (
	"context"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/proof"
	"otto/internal/review"
	"otto/internal/state"
	"strings"
)

type RepoRef = gitservice.Repo
type PRSummary = gitservice.PrSummary
type CreatePRRequest = gitservice.CreatePrRequest
type FileChange = gitservice.FileChange

// Options binds actual host-owned dependencies. It grants no caller authority;
// source HTTP/workspace authorizers remain a separate mandatory binding.
type Options struct {
	Store      *state.Store
	Proof      *proof.Service
	Secrets    SecretReader
	DataDir    string
	GitOptions gitservice.Options
	GitHost    RunGitHost
	Lifecycle  context.Context
}

type serviceGitFields struct {
	gitStore *gitservice.Store
}

func (o *Options) cloneGitOptions() {
	if o.GitOptions.Environment != nil {
		o.GitOptions.Environment = append([]string{}, o.GitOptions.Environment...)
	}
}

func (s *Service) initGitHost() {
	s.gitStore = gitservice.NewStore(s.o.Store)
	if !nilRunGitHost(s.o.GitHost) {
		s.gitHost = s.o.GitHost
		return
	}
	s.gitHost = &gitServiceRunHost{s: s}
}

func (s *Service) git(path string) *gitservice.LocalGit {
	o := s.o.GitOptions
	o.Lifecycle = s.ctx
	return gitservice.New(path, o)
}

type gitServiceRunHost struct {
	s *Service
}

func (h *gitServiceRunHost) GetRepo(ctx context.Context, id string) (RepoRef, error) {
	return h.s.gitStore.GetRepo(ctx, id)
}

func (h *gitServiceRunHost) ListRepos(ctx context.Context, workspaceID string) ([]RepoRef, error) {
	return h.s.gitStore.ListRepos(ctx, workspaceID)
}

func (h *gitServiceRunHost) CurrentOrDefaultBranch(ctx context.Context, repoPath string) *string {
	git := h.s.git(repoPath)
	defer git.Close()
	if branch, err := git.CurrentBranch(ctx); err == nil && strings.TrimSpace(branch) != "" && branch != "HEAD" {
		return &branch
	}
	return git.DefaultBranch(ctx)
}

func (h *gitServiceRunHost) BranchOrWorktreeExists(ctx context.Context, repoPath, branch, worktree string) bool {
	git := h.s.git(repoPath)
	defer git.Close()
	return git.BranchExists(ctx, branch) || git.WorktreeExists(ctx, worktree)
}

func (h *gitServiceRunHost) RevParse(ctx context.Context, repoPath, reference string) (string, error) {
	git := h.s.git(repoPath)
	defer git.Close()
	return git.RevParse(ctx, reference)
}

func (h *gitServiceRunHost) WorktreeAddIfAbsent(ctx context.Context, repoPath, path, branch, base string) error {
	git := h.s.git(repoPath)
	defer git.Close()
	_, err := git.WorktreeAddIfAbsent(ctx, path, branch, base)
	return err
}

func (h *gitServiceRunHost) WorktreeAttach(ctx context.Context, repoPath, path, branch string) error {
	git := h.s.git(repoPath)
	defer git.Close()
	return git.WorktreeAttach(ctx, path, branch)
}

func (h *gitServiceRunHost) WorktreeRemove(ctx context.Context, repoPath, worktreePath string) error {
	git := h.s.git(repoPath)
	defer git.Close()
	return git.WorktreeRemove(ctx, worktreePath)
}

func (h *gitServiceRunHost) RepoStatus(ctx context.Context, worktreePath string) (WorktreeStatus, error) {
	git := h.s.git(worktreePath)
	defer git.Close()
	st, err := git.Status(ctx)
	if err != nil {
		return WorktreeStatus{}, err
	}
	return WorktreeStatus{
		Branch:             st.Branch,
		UntrackedTruncated: st.UntrackedTruncated,
		OpInProgress:       st.OpInProgress,
		Changes:            st.Changes,
	}, nil
}

func (h *gitServiceRunHost) OpenProofGitReader(worktreePath string) (proof.GitRepoReader, func()) {
	git := h.s.git(worktreePath)
	return proof.WrapLocalGit(git), git.Close
}

func (h *gitServiceRunHost) PushBestEffort(ctx context.Context, worktreePath string, repo RepoRef) {
	git := h.s.git(worktreePath)
	defer git.Close()
	_, _ = git.PushWith(ctx, nil, false, h.s.transportCredential(ctx, repo))
}

func (h *gitServiceRunHost) PushRevision(ctx context.Context, worktreePath, revision, branch string, repo RepoRef) error {
	git := h.s.git(worktreePath)
	defer git.Close()
	return git.PushRevision(ctx, revision, branch, h.s.transportCredential(ctx, repo))
}

func (h *gitServiceRunHost) CreatePR(ctx context.Context, repo RepoRef, draft CreatePRRequest) (PRSummary, error) {
	provider, remote, err := h.s.boundProvider(ctx, repo)
	if err != nil {
		return PRSummary{}, err
	}
	return provider.CreatePR(ctx, remote, draft)
}

func (h *gitServiceRunHost) GetPR(ctx context.Context, repo RepoRef, ref string) (RemotePR, error) {
	provider, remote, err := h.s.boundProvider(ctx, repo)
	if err != nil {
		return RemotePR{}, err
	}
	number, err := sourceGitNumber(ref)
	if err != nil {
		return RemotePR{}, err
	}
	pr, err := provider.GetPR(ctx, remote, number)
	if err != nil {
		return RemotePR{}, err
	}
	comments := make([]RemotePRComment, 0, len(pr.Comments))
	for i := range pr.Comments {
		comments = append(comments, RemotePRComment{Author: pr.Comments[i].Author, Body: pr.Comments[i].Body})
	}
	return RemotePR{
		Number:        pr.Number,
		Title:         pr.Title,
		DescriptionMD: pr.DescriptionMD,
		URL:           pr.URL,
		Comments:      comments,
	}, nil
}

func (h *gitServiceRunHost) GetIssue(ctx context.Context, repo RepoRef, ref string) (RemoteIssue, error) {
	provider, remote, err := h.s.boundProvider(ctx, repo)
	if err != nil {
		return RemoteIssue{}, err
	}
	number, err := sourceGitNumber(ref)
	if err != nil {
		return RemoteIssue{}, err
	}
	issue, err := provider.GetIssue(ctx, remote, number)
	if err != nil {
		return RemoteIssue{}, err
	}
	return RemoteIssue{
		Number: issue.Number,
		Title:  issue.Title,
		Body:   issue.Body,
		URL:    issue.URL,
	}, nil
}

func (r *Runtime) draftPRForRun(ctx context.Context, user identity.User, run Run, base string) (review.DraftPRResponse, error) {
	return r.o.Reviews.DraftPRForRun(ctx, user, gitDraftRepo(run), review.DraftPRRequest{Base: base}, run.ID)
}

func gitDraftRepo(run Run) gitservice.Repo {
	repo := gitservice.Repo{WorkspaceID: run.WorkspaceID}
	if run.WorktreePath != nil {
		repo.Path = *run.WorktreePath
	}
	if run.RepoID != nil {
		repo.ID = *run.RepoID
	}
	return repo
}
