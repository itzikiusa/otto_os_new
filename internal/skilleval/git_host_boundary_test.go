package skilleval

import (
	"context"
	"errors"
	"os"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/orchestrator"
	"otto/internal/proof"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/skillevalscore"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
	"time"
)

type stubEvalGitHost struct {
	store            *state.Store
	resolvedRepo     *string
	headDiff         string
	headTruncated    bool
	headErr          error
	workingDiff      string
	workingTruncated bool
	workingErr       error
	headCalls        int
	workingCalls     int
	resolveRepoCalls int
}

func (s *stubEvalGitHost) UsesStore(store *state.Store) bool {
	return store != nil && s.store == store
}

func (s *stubEvalGitHost) ResolveRepoForCWD(context.Context, string, string) (*string, error) {
	s.resolveRepoCalls++
	return s.resolvedRepo, nil
}

func (s *stubEvalGitHost) DiffHeadCapped(context.Context, string, int) (string, bool, error) {
	s.headCalls++
	return s.headDiff, s.headTruncated, s.headErr
}

func (s *stubEvalGitHost) WorkingDiffWithUntrackedCapped(context.Context, string, int) (string, bool, error) {
	s.workingCalls++
	return s.workingDiff, s.workingTruncated, s.workingErr
}

func newBoundaryEvalRuntime(t *testing.T, host EvalGitHost) (*Runtime, identity.User, workspaces.Workspace) {
	t.Helper()
	ctx := context.Background()
	db, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	u, e := identity.New(db).Create(ctx, "editor-boundary", "private-unused", "Editor", false)
	if e != nil {
		t.Fatal(e)
	}
	work := workspaces.New(db)
	ws, e := work.Create(ctx, "Boundary", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(64)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	reg := meta.NewRegistry(nil, meta.Host{ResolvesOnPath: func(string) bool { return false }, LookupEnv: func(string) (string, bool) { return "", false }})
	home := t.TempDir()
	manager := sessionmanager.New(sessionsrepo.New(db), bus, reg, sessionmanager.Options{Home: home, DataDir: t.TempDir()})
	turns := agentrun.NewService(manager)
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(t.TempDir(), "never-launch"), Home: home, Lifecycle: ctx})
	if e != nil {
		t.Fatal(e)
	}
	runner.Close()
	t.Cleanup(func() { turns.Close(ctx); manager.ShutdownForRestart(ctx) })
	resolver, e := providerresolve.New(db, reg)
	if e != nil {
		t.Fatal(e)
	}
	p, e := proof.New(proof.Options{Store: db, Events: bus})
	if e != nil {
		t.Fatal(e)
	}
	evals := skillrepo.NewEvals(db)
	scoring, e := skillevalscore.New(skillevalscore.Options{Store: db, Evals: evals, Proof: p, GitHost: skillevalscore.NewNeutralGitHost(db), Events: bus})
	if e != nil {
		t.Fatal(e)
	}
	if stub, ok := host.(*stubEvalGitHost); ok && stub != nil && stub.store == nil {
		stub.store = db
	}
	if host == nil {
		host = NewNeutralEvalGitHost(db)
	}
	r, e := NewRuntime(ctx, RuntimeOptions{
		Store:        db,
		Evals:        evals,
		Golden:       skillrepo.NewGoldenTasks(db),
		Matrices:     skillrepo.NewMatrices(db),
		Workspaces:   work,
		Roles:        access.NewRoleChecker(db),
		Manager:      manager,
		Turns:        turns,
		Orchestrator: orchestrator.NewOrchestrator(runner),
		Registry:     reg,
		Resolver:     resolver,
		Library:      contextengine.NewLibrary(t.TempDir()),
		Trust:        sessionmanager.NewTrustStore(home),
		Scoring:      scoring,
		Proof:        p,
		Events:       bus,
		GitHost:      host,
		Home:         home,
		TempDir:      t.TempDir(),
		ScratchDir:   t.TempDir(),
	})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if e := r.Close(c); e != nil {
			t.Error(e)
		}
	})
	return r, u, ws
}

func TestEvalGitHostNeutralBoundaryFailsClosedOnDiffAndPreservesRegressionFallback(t *testing.T) {
	r, u, ws := newBoundaryEvalRuntime(t, nil)
	ctx := context.Background()
	v, e := r.o.Evals.CreateEval(ctx, ws.ID, "skill", "task", "fixture", 1, nil)
	if e != nil {
		t.Fatal(e)
	}
	it, e := r.o.Evals.AddIteration(ctx, v.ID, 1, nil, "skill", "body", "fixture", nil)
	if e != nil {
		t.Fatal(e)
	}
	wt := t.TempDir()
	if e = r.o.Evals.SetIterImpl(ctx, it.ID, nil, "", &wt); e != nil {
		t.Fatal(e)
	}
	if diff := r.validatorDiff(ctx, wt); diff != nil {
		t.Fatalf("neutral validatorDiff should omit unavailable git diff, got %q", *diff)
	}
	_, e = r.ImplDiff(ctx, u, v.ID, it.ID)
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Conflict {
		t.Fatalf("neutral ImplDiff should fail closed with core.Conflict, got %v", e)
	}
	g, e := r.Regression(ctx, u, v.ID, it.ID, skillmodel.RegressionReq{})
	if e != nil {
		t.Fatal(e)
	}
	if g.RepoKey != ws.ID {
		t.Fatalf("neutral Regression should preserve workspace fallback repo key %q, got %q", ws.ID, g.RepoKey)
	}
}

func TestEvalGitHostCustomStubDrivesDiffAndRepoResolutionWithoutGitService(t *testing.T) {
	resolved := "repo-key-1"
	stub := &stubEvalGitHost{
		resolvedRepo:     &resolved,
		headDiff:         "diff --git a/a b/a",
		headTruncated:    true,
		workingDiff:      "diff --git a/b b/b",
		workingTruncated: true,
	}
	r, u, ws := newBoundaryEvalRuntime(t, stub)
	ctx := context.Background()
	v, e := r.o.Evals.CreateEval(ctx, ws.ID, "skill", "task", "fixture", 1, nil)
	if e != nil {
		t.Fatal(e)
	}
	it, e := r.o.Evals.AddIteration(ctx, v.ID, 1, nil, "skill", "body", "fixture", nil)
	if e != nil {
		t.Fatal(e)
	}
	wt := filepath.Join(t.TempDir(), "wt")
	if e = os.MkdirAll(wt, 0700); e != nil {
		t.Fatal(e)
	}
	if e = r.o.Evals.SetIterImpl(ctx, it.ID, nil, "", &wt); e != nil {
		t.Fatal(e)
	}
	gotHead := r.validatorDiff(ctx, wt)
	if gotHead == nil || *gotHead != "diff --git a/a b/a\n… (diff truncated; inspect the repository for remaining changes)" || stub.headCalls != 1 {
		t.Fatalf("unexpected validatorDiff result=%v calls=%d", gotHead, stub.headCalls)
	}
	gotWork, e := r.ImplDiff(ctx, u, v.ID, it.ID)
	if e != nil || !gotWork.Truncated || gotWork.Diff != "diff --git a/b b/b\n… (diff truncated)" || stub.workingCalls != 1 {
		t.Fatalf("unexpected ImplDiff result=%+v err=%v calls=%d", gotWork, e, stub.workingCalls)
	}
	g, e := r.Regression(ctx, u, v.ID, it.ID, skillmodel.RegressionReq{})
	if e != nil || g.RepoKey != resolved || stub.resolveRepoCalls != 1 {
		t.Fatalf("unexpected Regression result=%+v err=%v calls=%d", g, e, stub.resolveRepoCalls)
	}
}
