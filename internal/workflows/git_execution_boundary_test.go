package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/identity"
	"otto/internal/prdraft"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

type fakeWorkflowWorktree struct {
	branch         string
	defaultBranch  string
	revCommits     map[string]string
	worktreeByRef  map[string]string
	addedWorktrees []string
}

func (f *fakeWorkflowWorktree) CurrentBranch(context.Context) (string, error) { return f.branch, nil }
func (f *fakeWorkflowWorktree) ResolveBase(context.Context, *string) (prdraft.ResolvedBase, error) {
	return prdraft.ResolvedBase{Branch: "main", DiffRef: "main"}, nil
}
func (f *fakeWorkflowWorktree) RangeDiffTextCapped(context.Context, string, string, int) (string, bool, error) {
	return "", false, nil
}
func (f *fakeWorkflowWorktree) DiffTextCapped(context.Context, *string, int) (string, bool, error) {
	return "", false, nil
}
func (f *fakeWorkflowWorktree) HasUncommittedChanges(context.Context) (bool, error) {
	return false, nil
}
func (f *fakeWorkflowWorktree) Close() {}
func (f *fakeWorkflowWorktree) WorktreeForBranch(_ context.Context, branch string) *string {
	if p, ok := f.worktreeByRef[branch]; ok {
		return &p
	}
	return nil
}
func (f *fakeWorkflowWorktree) DefaultBranch(context.Context) *string {
	if f.defaultBranch == "" {
		return nil
	}
	v := f.defaultBranch
	return &v
}
func (f *fakeWorkflowWorktree) RevParse(_ context.Context, ref string) (string, error) {
	if c, ok := f.revCommits[ref]; ok {
		return c, nil
	}
	return "", errors.New("not found")
}
func (f *fakeWorkflowWorktree) RunAutomation(context.Context, []string, bool) (string, error) {
	return "", errors.New("offline")
}
func (f *fakeWorkflowWorktree) WorktreeAddIfAbsent(_ context.Context, path, _, _ string) (bool, error) {
	f.addedWorktrees = append(f.addedWorktrees, path)
	return true, nil
}
func (f *fakeWorkflowWorktree) RunRead(context.Context, []string) (string, error) {
	return "", errors.New("not implemented")
}
func (f *fakeWorkflowWorktree) WorktreeExists(context.Context, string) bool { return false }
func (f *fakeWorkflowWorktree) CommitAllIfDirty(context.Context, string) (*string, error) {
	return nil, nil
}
func (f *fakeWorkflowWorktree) WorktreeRemoveChecked(context.Context, string, bool) error { return nil }
func (f *fakeWorkflowWorktree) OriginBranchExists(context.Context, string) bool           { return false }
func (f *fakeWorkflowWorktree) DeleteBranch(context.Context, string, bool) error          { return nil }
func (f *fakeWorkflowWorktree) WorktreeHooksSkipped(context.Context) bool                 { return false }

type fakeWorkflowGitHost struct {
	repos []WorkflowGitRepo
	wt    *fakeWorkflowWorktree
}

func (f *fakeWorkflowGitHost) UsesStore(*state.Store) bool { return true }
func (f *fakeWorkflowGitHost) Validate() error             { return nil }
func (f *fakeWorkflowGitHost) GetRepo(_ context.Context, id string) (WorkflowGitRepo, error) {
	for i := range f.repos {
		if f.repos[i].ID == id {
			return f.repos[i], nil
		}
	}
	return WorkflowGitRepo{}, errors.New("missing repo")
}
func (f *fakeWorkflowGitHost) ListRepos(_ context.Context, ws string) ([]WorkflowGitRepo, error) {
	out := []WorkflowGitRepo{}
	for i := range f.repos {
		if f.repos[i].WorkspaceID == ws {
			out = append(out, f.repos[i])
		}
	}
	return out, nil
}
func (f *fakeWorkflowGitHost) ListAllRepos(context.Context) ([]WorkflowGitRepo, error) {
	return append([]WorkflowGitRepo(nil), f.repos...), nil
}
func (f *fakeWorkflowGitHost) OpenWorktree(context.Context, string) WorkflowGitWorktree {
	return f.wt
}
func (f *fakeWorkflowGitHost) AuthorizePush(context.Context, identity.User, string) (WorkflowPushHandle, error) {
	return nil, errors.New("unused")
}
func (f *fakeWorkflowGitHost) CreatePR(context.Context, identity.User, string, WorkflowCreatePRRequest) (WorkflowCreatedPR, error) {
	return WorkflowCreatedPR{}, errors.New("unused")
}

func TestWorkflowGitExecutionBoundaryNeutralAndDecoupledHost(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Neutral host fails closed cleanly without importing gitservice.
	neutral := NeutralGitExecutionHost()
	if neutral.UsesStore(nil) {
		t.Fatal("neutral host must not claim store ownership")
	}
	if err := neutral.Validate(); err == nil || !strings.Contains(err.Error(), "git runtime is not installed") {
		t.Fatalf("expected neutral Validate refusal, got %v", err)
	}
	if _, err := neutral.GetRepo(ctx, "r1"); err == nil || !strings.Contains(err.Error(), "git runtime is not installed") {
		t.Fatalf("expected neutral GetRepo refusal, got %v", err)
	}
	if _, err := neutral.AuthorizePush(ctx, identity.User{ID: "u"}, "r1"); err == nil || !strings.Contains(err.Error(), "git runtime is not installed") {
		t.Fatalf("expected neutral AuthorizePush refusal, got %v", err)
	}
	if _, err := neutral.CreatePR(ctx, identity.User{ID: "u"}, "r1", WorkflowCreatePRRequest{}); err == nil || !strings.Contains(err.Error(), "git runtime is not installed") {
		t.Fatalf("expected neutral CreatePR refusal, got %v", err)
	}

	// Decoupled GitExecutionHost drives entry resolution, worktree provisioning,
	// and WorkflowReviewHost target resolution without otto/internal/gitservice.
	repoDir := t.TempDir()
	if err := os.MkdirAll(repoDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wt := &fakeWorkflowWorktree{
		branch:        "main",
		defaultBranch: "main",
		revCommits:    map[string]string{"main": "deadbeef1234"},
		worktreeByRef: map[string]string{},
	}
	host := &fakeWorkflowGitHost{
		repos: []WorkflowGitRepo{{ID: "repo-1", WorkspaceID: "ws-1", Name: "alpha", Path: repoDir}},
		wt:    wt,
	}
	entries := resolveWorkflowEntries(ctx, host, "ws-1", []RepoEntry{
		{Repo: "alpha", Kind: "worktree", Name: repoDir},
		{Repo: "alpha", Kind: "branch", Name: "missing-branch"},
	}, nil, t.TempDir())
	if len(entries) != 2 || entries[0].Error != nil || entries[0].RepoID == nil || *entries[0].RepoID != "repo-1" || entries[0].Base == nil || *entries[0].Base != "main" {
		t.Fatalf("unexpected resolved entries[0]: %+v", entries[0])
	}
	if entries[1].Error == nil || !strings.Contains(*entries[1].Error, "not checked out") {
		t.Fatalf("expected missing-branch error, got %+v", entries[1])
	}

	dataDir := t.TempDir()
	primary, failures := provisionWorkflowWorktrees(ctx, host, "run-42", entries, dataDir)
	if len(failures) != 0 || primary == nil || *primary != filepath.Join(dataDir, "workflow-runs", "run-42", "alpha") || len(wt.addedWorktrees) != 1 {
		t.Fatalf("unexpected provisioning result primary=%v failures=%v added=%v", primary, failures, wt.addedWorktrees)
	}

	reviewHost := &WorkflowReviewHost{GitHost: host, Home: t.TempDir()}
	targets, _, err := reviewHost.resolveTargets(ctx, "ws-1", json.RawMessage(`{"repo_id":"repo-1"}`), json.RawMessage(`{}`), nil, repoDir, nil)
	if err != nil || len(targets) != 1 || targets[0].RepoID != "repo-1" {
		t.Fatalf("unexpected review targets: %+v err=%v", targets, err)
	}
}
