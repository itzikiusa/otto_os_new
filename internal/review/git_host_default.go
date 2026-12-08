//go:build !otto_git_plugin_only

package review

import (
	"context"
	"errors"
	"log/slog"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/findingsrepo"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/improve"
	"otto/internal/issues"
	"otto/internal/meta"
	"otto/internal/prdraft"
	"otto/internal/proof"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strconv"
)

type RepoRef = gitservice.Repo
type ResolvedBase = gitservice.ResolvedBase
type DiffResponse = gitservice.DiffResponse
type FileDiff = gitservice.FileDiff
type DiffHunk = gitservice.Hunk
type DiffLine = gitservice.DiffLine

type RuntimeOptions struct {
	Reviews       *Repository
	Users         *identity.Repo
	Workspaces    *workspaces.Repo
	GitStore      *gitservice.Store
	GitHost       ReviewGitHost
	Manager       *sessionmanager.Manager
	Runs          *agentrun.Service
	Registry      *meta.Registry
	Resolver      *providerresolve.Resolver
	Library       *contextengine.Library
	Trust         *sessionmanager.TrustStore
	Settings      *settings.SettingsRepo
	Events        *events.Bus
	Findings      *findingsrepo.Repository
	FindingEvents *findingsrepo.Events
	Proof         *proof.Service
	Feedback      *improve.FeedbackService
	Home, TempDir string
	Pool          *ReviewerPool
	GitOptions    gitservice.Options
}

// PRServices borrows the daemon's credential authority and shared issue pool.
// Runtime.Close must join reviews before these dependencies are closed.
type PRServices struct {
	Secrets         SecretReader
	Issues          *issues.Repository
	Clients         *issues.ClientPool
	ProviderFactory func(gitservice.Account, string) (gitservice.GitProvider, error)
}

func (o RuntimeOptions) hasGitHost() bool {
	return !nilReviewGitHost(o.GitHost) || o.GitStore != nil
}

func (o *RuntimeOptions) resolveGitHost() ReviewGitHost {
	if !nilReviewGitHost(o.GitHost) {
		return o.GitHost
	}
	if o.GitStore == nil {
		return nil
	}
	var store *state.Store
	if o.Reviews != nil {
		store = o.Reviews.store
	}
	return &gitServiceReviewHost{
		store:     o.GitStore,
		reviewsDB: store,
		opts:      o,
	}
}

type gitServiceReviewHost struct {
	store     *gitservice.Store
	reviewsDB *state.Store
	opts      *RuntimeOptions
}

func (h *gitServiceReviewHost) GetRepo(ctx context.Context, id string) (RepoRef, error) {
	return h.store.GetRepo(ctx, id)
}

func (h *gitServiceReviewHost) RevParseHead(ctx context.Context, path string) (string, error) {
	git := gitservice.New(path, h.opts.GitOptions)
	defer git.Close()
	return git.RevParse(ctx, "HEAD")
}

func (h *gitServiceReviewHost) ResolveBase(ctx context.Context, path string, want *string) (ResolvedBase, error) {
	git := gitservice.New(path, h.opts.GitOptions)
	defer git.Close()
	return git.ResolveBase(ctx, want)
}

func (h *gitServiceReviewHost) ReviewDiffText(ctx context.Context, path, diffRef string) (string, error) {
	git := gitservice.New(path, h.opts.GitOptions)
	defer git.Close()
	return git.ReviewDiffText(ctx, diffRef)
}

func (h *gitServiceReviewHost) CurrentBranch(ctx context.Context, path string) (string, error) {
	git := gitservice.New(path, h.opts.GitOptions)
	defer git.Close()
	return git.CurrentBranch(ctx)
}

func (h *gitServiceReviewHost) StagedDiffTextCapped(ctx context.Context, path string, maxBytes int) (string, bool, error) {
	git := gitservice.New(path, h.opts.GitOptions)
	defer git.Close()
	return git.StagedDiffTextCapped(ctx, maxBytes)
}

func (h *gitServiceReviewHost) DiffTextCapped(ctx context.Context, path string, base *string, maxBytes int) (string, bool, error) {
	git := gitservice.New(path, h.opts.GitOptions)
	defer git.Close()
	return git.DiffTextCapped(ctx, base, maxBytes)
}

func (h *gitServiceReviewHost) OpenPRDraftReader(path string) (prdraft.RepoReader, func(), error) {
	git := gitservice.New(path, h.opts.GitOptions)
	return reviewPRDraftReader{git: git}, git.Close, nil
}

func (h *gitServiceReviewHost) LocalBranchFacts(ctx context.Context, repoPath, source, target string) (*uint64, string) {
	git := gitservice.New(repoPath, h.opts.GitOptions)
	defer git.Close()
	fresh := "unknown"
	ancestor, e := git.IsAncestor(ctx, "origin/"+target, source)
	if e == nil {
		if ancestor {
			fresh = "fresh"
		} else {
			fresh = "behind"
		}
	} else {
		var domain core.Error
		if errors.As(e, &domain) && domain.Kind == core.Invalid {
			return nil, "unknown"
		}
	}
	if !git.BranchExists(ctx, source) {
		return nil, "unknown"
	}
	out, e := git.RunRead(ctx, []string{"rev-list", "--count", "origin/" + source + ".." + source, "--"})
	if e != nil {
		return nil, fresh
	}
	n, e := strconv.ParseUint(trim(out), 10, 64)
	if e != nil {
		return nil, fresh
	}
	return &n, fresh
}

func (h *gitServiceReviewHost) providerOptions(services PRServices) gitservice.ProviderContextOptions {
	return gitservice.ProviderContextOptions{
		Store:           h.store,
		Secrets:         services.Secrets,
		ProviderFactory: services.ProviderFactory,
		RefreshRemote: func(ctx context.Context, repo gitservice.Repo) (gitservice.Repo, error) {
			g := gitservice.New(repo.Path, h.opts.GitOptions)
			defer g.Close()
			return gitservice.RefreshRepoRemote(ctx, h.store, repo, g.RemoteURL(ctx))
		},
		CanEditWorkspace: func(ctx context.Context, a auth.Context, id string) error {
			return access.NewRoleChecker(h.reviewsDB).Check(ctx, a.EffectiveUser, id, auth.Editor)
		},
	}
}

func (h *gitServiceReviewHost) FetchPRDiffAndMeta(ctx context.Context, caller auth.Context, repo RepoRef, pr uint64, services PRServices) (PRDiffAndMeta, error) {
	provider, remote, _, e := gitservice.ResolveProviderContext(ctx, caller, repo, h.providerOptions(services))
	if e != nil {
		return PRDiffAndMeta{}, e
	}
	diff, e := provider.GetPRDiff(ctx, remote, pr)
	if e != nil {
		return PRDiffAndMeta{}, e
	}
	out := PRDiffAndMeta{Diff: diff}
	detail, e := provider.GetPR(ctx, remote, pr)
	if e == nil {
		src, dst := detail.SourceBranch, detail.TargetBranch
		out.SourceBranch = &src
		out.TargetBranch = &dst
		out.HeadSHA = detail.HeadSHA
		out.HasDetail = true
	} else {
		out.DetailErr = e
	}
	return out, nil
}

func (h *gitServiceReviewHost) FetchPRReadiness(ctx context.Context, caller auth.Context, repo RepoRef, pr uint64, services PRServices) (PRReadinessFacts, error) {
	provider, remote, _, e := gitservice.ResolveProviderContext(ctx, caller, repo, h.providerOptions(services))
	if e != nil {
		return PRReadinessFacts{}, e
	}
	detail, e := provider.GetPR(ctx, remote, pr)
	if e != nil {
		return PRReadinessFacts{}, e
	}
	return PRReadinessFacts{
		CIStatus:     detail.CIStatus,
		Approvals:    uint64(len(detail.ApprovedBy)),
		Mergeable:    detail.Mergeable,
		SourceBranch: detail.SourceBranch,
		TargetBranch: detail.TargetBranch,
	}, nil
}

func (h *gitServiceReviewHost) PostPRComment(ctx context.Context, caller auth.Context, repo RepoRef, pr uint64, comment Comment, services PRServices) bool {
	provider, remote, _, e := gitservice.ResolveProviderContext(ctx, caller, repo, h.providerOptions(services))
	if e != nil {
		slog.Warn("failed to resolve provider for approve", "comment", comment.ID, "error", e)
		return false
	}
	return postResolvedReviewComment(ctx, provider, remote, pr, comment)
}

func postResolvedReviewComment(ctx context.Context, provider gitservice.GitProvider, remote gitservice.RemoteRef, pr uint64, comment Comment) bool {
	request := gitservice.NewPrCommentRequest{Body: comment.Body, Path: comment.Path, Line: comment.Line}
	_, e := provider.Comment(ctx, remote, pr, request)
	if e == nil {
		return true
	}
	if comment.Path == nil || comment.Line == nil || !InlineAnchorRejected(e) {
		slog.Warn("failed to post comment to PR", "comment", comment.ID, "error", e)
		return false
	}
	general := gitservice.NewPrCommentRequest{Body: GeneralCommentBody(comment)}
	if _, e = provider.Comment(ctx, remote, pr, general); e != nil {
		slog.Warn("failed to post fallback comment to PR", "comment", comment.ID, "error", e)
		return false
	}
	return true
}

func (h *gitServiceReviewHost) transportCredential(ctx context.Context, repo RepoRef, services PRServices) *gitservice.TransportCredential {
	if repo.GitAccountID == nil || services.Secrets == nil {
		return nil
	}
	acc, e := h.store.GetAccount(ctx, *repo.GitAccountID)
	if e != nil {
		return nil
	}
	token, ok, e := services.Secrets.Get(acc.TokenRef)
	if e != nil || !ok {
		return nil
	}
	c, e := gitservice.NewTransportCredential(token, acc, repo.RemoteURL)
	if e != nil {
		return nil
	}
	return &c
}

func (h *gitServiceReviewHost) MaterializePRWorktreeForRepo(ctx context.Context, repo RepoRef, temp, id string, pr uint64, source, head *string, suffix string, services PRServices) *PRWorktree {
	credential := h.transportCredential(ctx, repo, services)
	git := gitservice.New(repo.Path, h.opts.GitOptions)
	defer git.Close()
	return MaterializePRWorktree(ctx, git, temp, id, pr, source, head, suffix, credential)
}

func (h *gitServiceReviewHost) MaterializeLocalRetryWorktree(ctx context.Context, repoPath, path, branch, head string) bool {
	git := gitservice.New(repoPath, h.opts.GitOptions)
	defer git.Close()
	_ = git.WorktreeRemove(ctx, path)
	return git.WorktreeAdd(ctx, path, branch, head) == nil
}

func (h *gitServiceReviewHost) TeardownPRWorktreeForRepo(ctx context.Context, repoPath string, wt PRWorktree) {
	options := h.opts.GitOptions
	options.Lifecycle = ctx
	git := gitservice.New(repoPath, options)
	defer git.Close()
	TeardownPRWorktree(ctx, git, wt)
}

type reviewPRDraftReader struct {
	git *gitservice.LocalGit
}

func (r reviewPRDraftReader) CurrentBranch(ctx context.Context) (string, error) {
	return r.git.CurrentBranch(ctx)
}
func (r reviewPRDraftReader) ResolveBase(ctx context.Context, want *string) (prdraft.ResolvedBase, error) {
	b, err := r.git.ResolveBase(ctx, want)
	if err != nil {
		return prdraft.ResolvedBase{}, err
	}
	return prdraft.ResolvedBase{Branch: b.Branch, DiffRef: b.DiffRef}, nil
}
func (r reviewPRDraftReader) RangeDiffTextCapped(ctx context.Context, base, head string, maximum int) (string, bool, error) {
	return r.git.RangeDiffTextCapped(ctx, base, head, maximum)
}
func (r reviewPRDraftReader) DiffTextCapped(ctx context.Context, base *string, maximum int) (string, bool, error) {
	return r.git.DiffTextCapped(ctx, base, maximum)
}
func (r reviewPRDraftReader) HasUncommittedChanges(ctx context.Context) (bool, error) {
	st, err := r.git.Status(ctx)
	if err != nil {
		return false, err
	}
	return len(st.Changes) > 0, nil
}
