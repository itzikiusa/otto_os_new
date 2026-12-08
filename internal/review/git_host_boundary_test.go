package review

import (
	"context"
	"errors"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/findingsrepo"
	"otto/internal/identity"
	"otto/internal/improve"
	"otto/internal/meta"
	"otto/internal/orchestrator"
	"otto/internal/prdraft"
	"otto/internal/proof"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
	"time"
)

type stubReviewGitHost struct {
	repos        map[string]RepoRef
	resolvedBase ResolvedBase
	diffText     string
	headSHA      string
	branch       string
	readiness    PRReadinessFacts
	unpushed     *uint64
	freshness    string
	stagedDiff   string
	workingDiff  string
}

func (s *stubReviewGitHost) GetRepo(_ context.Context, id string) (RepoRef, error) {
	r, ok := s.repos[id]
	if !ok {
		return RepoRef{}, core.Error{Kind: core.NotFound, Detail: "repo"}
	}
	return r, nil
}
func (s *stubReviewGitHost) RevParseHead(context.Context, string) (string, error) {
	return s.headSHA, nil
}
func (s *stubReviewGitHost) ResolveBase(context.Context, string, *string) (ResolvedBase, error) {
	return s.resolvedBase, nil
}
func (s *stubReviewGitHost) ReviewDiffText(context.Context, string, string) (string, error) {
	return s.diffText, nil
}
func (s *stubReviewGitHost) CurrentBranch(context.Context, string) (string, error) {
	return s.branch, nil
}
func (s *stubReviewGitHost) StagedDiffTextCapped(context.Context, string, int) (string, bool, error) {
	return s.stagedDiff, false, nil
}
func (s *stubReviewGitHost) DiffTextCapped(context.Context, string, *string, int) (string, bool, error) {
	return s.workingDiff, false, nil
}
func (s *stubReviewGitHost) OpenPRDraftReader(string) (prdraft.RepoReader, func(), error) {
	return nil, nil, reviewGitDisabledError()
}
func (s *stubReviewGitHost) LocalBranchFacts(context.Context, string, string, string) (*uint64, string) {
	return s.unpushed, s.freshness
}
func (s *stubReviewGitHost) FetchPRDiffAndMeta(context.Context, auth.Context, RepoRef, uint64, PRServices) (PRDiffAndMeta, error) {
	return PRDiffAndMeta{}, reviewGitDisabledError()
}
func (s *stubReviewGitHost) FetchPRReadiness(context.Context, auth.Context, RepoRef, uint64, PRServices) (PRReadinessFacts, error) {
	return s.readiness, nil
}
func (s *stubReviewGitHost) PostPRComment(context.Context, auth.Context, RepoRef, uint64, Comment, PRServices) bool {
	return false
}
func (s *stubReviewGitHost) MaterializePRWorktreeForRepo(context.Context, RepoRef, string, string, uint64, *string, *string, string, PRServices) *PRWorktree {
	return nil
}
func (s *stubReviewGitHost) MaterializeLocalRetryWorktree(context.Context, string, string, string, string) bool {
	return false
}
func (s *stubReviewGitHost) TeardownPRWorktreeForRepo(context.Context, string, PRWorktree) {}

func newBoundaryReviewRuntime(t *testing.T, host ReviewGitHost) (*Runtime, identity.User, workspaces.Workspace) {
	t.Helper()
	ctx := context.Background()
	db, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	users := identity.New(db)
	u, e := users.Create(ctx, "review-boundary", "unused", "Reviewer", false)
	if e != nil {
		t.Fatal(e)
	}
	wsRepo := workspaces.New(db)
	ws, e := wsRepo.Create(ctx, "Boundary", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(64)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	home := t.TempDir()
	reg := meta.NewRegistry(nil, meta.Host{ResolvesOnPath: func(string) bool { return false }, LookupEnv: func(string) (string, bool) { return "", false }})
	manager := sessionmanager.New(sessionsrepo.New(db), bus, reg, sessionmanager.Options{Home: home, DataDir: t.TempDir()})
	runs := agentrun.NewService(manager)
	t.Cleanup(func() { runs.Close(ctx); manager.ShutdownForRestart(ctx) })
	resolver, e := providerresolve.New(db, reg)
	if e != nil {
		t.Fatal(e)
	}
	proofs, e := proof.New(proof.Options{Store: db, Events: bus})
	if e != nil {
		t.Fatal(e)
	}
	lib := contextengine.NewLibrary(t.TempDir())
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(home, "review-feedback-must-not-exist"), Home: home, Lifecycle: ctx, ScratchRoot: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(runner.Close)
	producer, e := improve.NewRealProposalProducer(orchestrator.NewOrchestrator(runner))
	if e != nil {
		t.Fatal(e)
	}
	feedback, e := improve.NewFeedbackService(improve.FeedbackOptions{Store: db, Events: bus, Home: home, LibraryRoot: lib.Root, Producer: producer})
	if e != nil {
		t.Fatal(e)
	}
	rt, e := NewRuntime(ctx, RuntimeOptions{
		Reviews:       NewRepository(db),
		Users:         users,
		Workspaces:    wsRepo,
		GitHost:       host,
		Manager:       manager,
		Runs:          runs,
		Registry:      reg,
		Resolver:      resolver,
		Library:       lib,
		Trust:         sessionmanager.NewTrustStore(home),
		Settings:      settings.New(db),
		Events:        bus,
		Findings:      findingsrepo.New(db),
		FindingEvents: findingsrepo.NewEvents(db),
		Proof:         proofs,
		Feedback:      feedback,
		Home:          home,
		TempDir:       t.TempDir(),
	})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if e := rt.Close(c); e != nil {
			t.Error(e)
		}
	})
	return rt, u, ws
}

func TestReviewGitHostNeutralFailsClosedAndPreservesReadinessDefaults(t *testing.T) {
	rt, u, ws := newBoundaryReviewRuntime(t, NewNeutralReviewGitHost())
	ctx := context.Background()

	_, e := rt.PrepareBranchReview(ctx, BranchReviewRequest{RepoID: "repo-1", WorktreePath: ws.RootPath})
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Conflict {
		t.Fatalf("neutral PrepareBranchReview should fail closed with core.Conflict, got %v", e)
	}
	_, e = rt.DraftCommit(ctx, u, RepoRef{ID: "repo-1", WorkspaceID: ws.ID, Path: ws.RootPath})
	if !errors.As(e, &ce) || ce.Kind != core.Conflict {
		t.Fatalf("neutral DraftCommit should fail closed with core.Conflict, got %v", e)
	}
	_, e = rt.DraftPR(ctx, u, RepoRef{ID: "repo-1", WorkspaceID: ws.ID, Path: ws.RootPath}, DraftPRRequest{})
	if !errors.As(e, &ce) || ce.Kind != core.Conflict {
		t.Fatalf("neutral DraftPR should fail closed with core.Conflict, got %v", e)
	}
	readiness, e := rt.ComputeReadiness(ctx, auth.Context{EffectiveUser: u}, RepoRef{ID: "repo-1", WorkspaceID: ws.ID, Path: ws.RootPath}, 7, nil, PRServices{})
	if e != nil || readiness.CIStatus != "none" || readiness.BranchFreshness != "unknown" || readiness.Unpushed != nil {
		t.Fatalf("neutral ComputeReadiness should return safe best-effort defaults, got %+v err=%v", readiness, e)
	}
}

func TestReviewGitHostCustomStubDrivesPrepareBranchAndReadinessWithoutGitService(t *testing.T) {
	ci := "success"
	mergeable := true
	unpushed := uint64(2)
	stub := &stubReviewGitHost{
		repos: map[string]RepoRef{},
		resolvedBase: ResolvedBase{
			DiffRef: "origin/main...HEAD",
			Branch:  "main",
		},
		diffText:  "--- a/foo.go\n+++ b/foo.go\n@@ -1 +1 @@\n-old\n+new\n",
		headSHA:   "abc1234deadbeef",
		branch:    "feat/boundary",
		readiness: PRReadinessFacts{CIStatus: &ci, Approvals: 2, Mergeable: &mergeable, SourceBranch: "feat/boundary", TargetBranch: "main"},
		unpushed:  &unpushed,
		freshness: "fresh",
	}
	rt, u, ws := newBoundaryReviewRuntime(t, stub)
	stub.repos["repo-1"] = RepoRef{ID: "repo-1", WorkspaceID: ws.ID, Name: "widgets", Path: ws.RootPath}
	ctx := context.Background()

	prepared, e := rt.PrepareBranchReview(ctx, BranchReviewRequest{RepoID: "repo-1", WorktreePath: ws.RootPath, FreezeForWorkflow: true})
	if e != nil {
		t.Fatal(e)
	}
	snap := prepared.Snapshot()
	if snap.Head != "abc1234deadbeef" || snap.Resolved.Branch != "main" || snap.NoChanges || snap.DiffSHA256 == "" {
		t.Fatalf("unexpected branch snapshot: %+v", snap)
	}
	readiness, e := rt.ComputeReadiness(ctx, auth.Context{EffectiveUser: u}, stub.repos["repo-1"], 12, nil, PRServices{})
	if e != nil || readiness.CIStatus != "success" || readiness.Approvals != 2 || readiness.Mergeable == nil || !*readiness.Mergeable || readiness.Unpushed == nil || *readiness.Unpushed != 2 || readiness.BranchFreshness != "fresh" {
		t.Fatalf("unexpected readiness: %+v err=%v", readiness, e)
	}
}
