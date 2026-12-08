//go:build !otto_git_plugin_only

package workflows

import (
	"context"
	"fmt"
	"otto/internal/auth"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/prdraft"
	"otto/internal/state"
	"otto/internal/transcript"
)

// WorkflowGitHost borrows the host's actual repository, forge and proof services.
// Every LocalGit instance is owned by the workflow operation and closed before
// its driver releases these borrowed services.
type WorkflowGitHost struct {
	Store           *gitservice.Store
	Options         gitservice.Options
	ProviderContext gitservice.ProviderContextOptions
	Proof           gitservice.PRProofHost
}

func (h *WorkflowGitHost) clone() *WorkflowGitHost {
	if h == nil {
		return nil
	}
	out := *h
	out.Options.Environment = append([]string(nil), out.Options.Environment...)
	return &out
}

func (h *WorkflowGitHost) asGitExecutionHost() GitExecutionHost {
	if h == nil {
		return nil
	}
	return h
}

func (h *WorkflowGitHost) UsesStore(db *state.Store) bool {
	return h != nil && h.Store != nil && h.Store.UsesStore(db)
}

func (h *WorkflowGitHost) Validate() error {
	return h.validate()
}

func (h *WorkflowGitHost) validate() error {
	if h == nil || h.Store == nil || h.ProviderContext.Store != h.Store || nilInterface(h.ProviderContext.Secrets) || h.ProviderContext.RefreshRemote == nil || h.ProviderContext.CanEditWorkspace == nil {
		return fmt.Errorf("workflow Git host requires same actual repository store, secrets, remote reader and workspace authority")
	}
	return nil
}

func toWorkflowGitRepo(r gitservice.Repo) WorkflowGitRepo {
	return WorkflowGitRepo{
		ID:          r.ID,
		WorkspaceID: r.WorkspaceID,
		Name:        r.Name,
		Path:        r.Path,
	}
}

func (h *WorkflowGitHost) GetRepo(ctx context.Context, id string) (WorkflowGitRepo, error) {
	r, err := h.Store.GetRepo(ctx, id)
	if err != nil {
		return WorkflowGitRepo{}, err
	}
	return toWorkflowGitRepo(r), nil
}

func (h *WorkflowGitHost) ListRepos(ctx context.Context, workspaceID string) ([]WorkflowGitRepo, error) {
	rows, err := h.Store.ListRepos(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]WorkflowGitRepo, 0, len(rows))
	for i := range rows {
		out = append(out, toWorkflowGitRepo(rows[i]))
	}
	return out, nil
}

func (h *WorkflowGitHost) ListAllRepos(ctx context.Context) ([]WorkflowGitRepo, error) {
	rows, err := h.Store.ListAllRepos(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]WorkflowGitRepo, 0, len(rows))
	for i := range rows {
		out = append(out, toWorkflowGitRepo(rows[i]))
	}
	return out, nil
}

func (h *WorkflowGitHost) local(ctx context.Context, path string) *gitservice.LocalGit {
	options := h.Options
	options.Lifecycle = ctx
	return gitservice.New(path, options)
}

type workflowLocalGitWorktree struct {
	local *gitservice.LocalGit
}

func (w *workflowLocalGitWorktree) CurrentBranch(ctx context.Context) (string, error) {
	return w.local.CurrentBranch(ctx)
}
func (w *workflowLocalGitWorktree) ResolveBase(ctx context.Context, want *string) (prdraft.ResolvedBase, error) {
	b, err := w.local.ResolveBase(ctx, want)
	if err != nil {
		return prdraft.ResolvedBase{}, err
	}
	return prdraft.ResolvedBase{Branch: b.Branch, DiffRef: b.DiffRef}, nil
}
func (w *workflowLocalGitWorktree) RangeDiffTextCapped(ctx context.Context, base, head string, maximum int) (string, bool, error) {
	return w.local.RangeDiffTextCapped(ctx, base, head, maximum)
}
func (w *workflowLocalGitWorktree) DiffTextCapped(ctx context.Context, base *string, maximum int) (string, bool, error) {
	return w.local.DiffTextCapped(ctx, base, maximum)
}
func (w *workflowLocalGitWorktree) HasUncommittedChanges(ctx context.Context) (bool, error) {
	st, err := w.local.Status(ctx)
	if err != nil {
		return false, err
	}
	return len(st.Changes) > 0, nil
}
func (w *workflowLocalGitWorktree) Close() { w.local.Close() }
func (w *workflowLocalGitWorktree) WorktreeForBranch(ctx context.Context, branch string) *string {
	return w.local.WorktreeForBranch(ctx, branch)
}
func (w *workflowLocalGitWorktree) DefaultBranch(ctx context.Context) *string {
	return w.local.DefaultBranch(ctx)
}
func (w *workflowLocalGitWorktree) RevParse(ctx context.Context, reference string) (string, error) {
	return w.local.RevParse(ctx, reference)
}
func (w *workflowLocalGitWorktree) RunAutomation(ctx context.Context, args []string, isRemote bool) (string, error) {
	return w.local.RunAutomation(ctx, args, isRemote)
}
func (w *workflowLocalGitWorktree) WorktreeAddIfAbsent(ctx context.Context, path, branch, base string) (bool, error) {
	return w.local.WorktreeAddIfAbsent(ctx, path, branch, base)
}
func (w *workflowLocalGitWorktree) RunRead(ctx context.Context, args []string) (string, error) {
	return w.local.RunRead(ctx, args)
}
func (w *workflowLocalGitWorktree) WorktreeExists(ctx context.Context, path string) bool {
	return w.local.WorktreeExists(ctx, path)
}
func (w *workflowLocalGitWorktree) CommitAllIfDirty(ctx context.Context, message string) (*string, error) {
	return w.local.CommitAllIfDirty(ctx, message)
}
func (w *workflowLocalGitWorktree) WorktreeRemoveChecked(ctx context.Context, path string, force bool) error {
	return w.local.WorktreeRemoveChecked(ctx, path, force)
}
func (w *workflowLocalGitWorktree) OriginBranchExists(ctx context.Context, branch string) bool {
	return w.local.OriginBranchExists(ctx, branch)
}
func (w *workflowLocalGitWorktree) DeleteBranch(ctx context.Context, name string, force bool) error {
	return w.local.DeleteBranch(ctx, name, force)
}
func (w *workflowLocalGitWorktree) WorktreeHooksSkipped(ctx context.Context) bool {
	return w.local.WorktreeHooksSkipped(ctx)
}

func (h *WorkflowGitHost) OpenWorktree(ctx context.Context, path string) WorkflowGitWorktree {
	return &workflowLocalGitWorktree{local: h.local(ctx, path)}
}

type workflowGitPushHandle struct {
	credential *gitservice.TransportCredential
}

func (p workflowGitPushHandle) Push(ctx context.Context, wt WorkflowGitWorktree) error {
	lw, ok := wt.(*workflowLocalGitWorktree)
	if !ok || lw == nil || lw.local == nil {
		return invalid("git push requires active local worktree handle")
	}
	_, err := lw.local.PushWith(ctx, nil, false, p.credential)
	return err
}

func (h *WorkflowGitHost) AuthorizePush(ctx context.Context, user identity.User, repoID string) (WorkflowPushHandle, error) {
	repo, err := h.Store.GetRepo(ctx, repoID)
	if err != nil {
		return nil, err
	}
	cred, err := h.pushCredential(ctx, repo, user)
	if err != nil {
		return nil, err
	}
	return workflowGitPushHandle{credential: cred}, nil
}

func (h *WorkflowGitHost) CreatePR(ctx context.Context, user identity.User, repoID string, req WorkflowCreatePRRequest) (WorkflowCreatedPR, error) {
	repo, err := h.Store.GetRepo(ctx, repoID)
	if err != nil {
		return WorkflowCreatedPR{}, err
	}
	allow := req.AllowUnproven
	created, err := gitservice.CreatePRForRepo(ctx, auth.Automation(user, "workflow"), repo, gitservice.CreatePrRequest{
		Title:         req.Title,
		Description:   req.Description,
		SourceBranch:  req.SourceBranch,
		TargetBranch:  req.TargetBranch,
		AllowUnproven: &allow,
	}, h.ProviderContext, h.Proof)
	if err != nil {
		return WorkflowCreatedPR{}, err
	}
	return WorkflowCreatedPR{Number: created.Number, URL: created.URL}, nil
}

// Authorize before credential access and any push. Source checks this same
// ownership rule later at PR creation; moving it ahead fixes that side-effect
// ordering without changing who is authorized.
func (h *WorkflowGitHost) pushCredential(ctx context.Context, repo gitservice.Repo, user identity.User) (*gitservice.TransportCredential, error) {
	if repo.GitAccountID == nil {
		return nil, nil
	}
	account, e := h.Store.GetAccount(ctx, *repo.GitAccountID)
	if e != nil {
		return nil, e
	}
	if e = auth.AuthorizeOwner(account, user); e != nil {
		return nil, e
	}
	token, ok, e := h.ProviderContext.Secrets.Get(account.TokenRef)
	if e != nil || !ok {
		return nil, nil
	}
	credential, e := gitservice.NewTransportCredential(token, account, repo.RemoteURL)
	if e != nil {
		return nil, e
	}
	return &credential, nil
}

func matchWorkflowRepoPath(rows []gitservice.Repo, path string) *gitservice.Repo {
	target := canonicalWorkflowPath(path)
	var best *gitservice.Repo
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

func (h *WorkflowGitHost) mainWorktree(ctx context.Context, path string) (string, error) {
	return workflowMainWorktree(ctx, h, path)
}

func (h *WorkflowGitHost) resolvePath(ctx context.Context, workspace, path, home string) *string {
	return resolveWorkflowRepoPath(ctx, h, workspace, path, home)
}

func (h *WorkflowGitHost) dedicated(ctx context.Context, repo gitservice.Repo, path string) bool {
	return workflowDedicatedWorktree(ctx, h, toWorkflowGitRepo(repo), path)
}

func (h *WorkflowGitHost) resolveEntries(ctx context.Context, workspace string, entries []RepoEntry, runBase *string, home string) []RepoEntry {
	return resolveWorkflowEntries(ctx, h, workspace, entries, runBase, home)
}

func (h *WorkflowGitHost) resolveWorkflowBase(ctx context.Context, root, base string) *string {
	return resolveWorkflowBase(ctx, h, root, base)
}

func (h *WorkflowGitHost) provision(ctx context.Context, runID string, entries []RepoEntry, dataDir string) (*string, []string) {
	return provisionWorkflowWorktrees(ctx, h, runID, entries, dataDir)
}
