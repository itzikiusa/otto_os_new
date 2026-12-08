package skilleval

import (
	"context"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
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
	"strings"
	"testing"
	"time"
)

func evalRuntimeFixture(t *testing.T) (*Runtime, identity.User, workspaces.Workspace) {
	t.Helper()
	ctx := context.Background()
	db, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	u, e := identity.New(db).Create(ctx, "editor", "private-unused", "Editor", false)
	if e != nil {
		t.Fatal(e)
	}
	work := workspaces.New(db)
	ws, e := work.Create(ctx, "Owned", t.TempDir(), u.ID)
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
	scoreOpts := skillevalscore.Options{Store: db, Evals: evals, Proof: p, Events: bus}
	runtimeOpts := RuntimeOptions{Store: db, Evals: evals, Golden: skillrepo.NewGoldenTasks(db), Matrices: skillrepo.NewMatrices(db), Workspaces: work, Roles: access.NewRoleChecker(db), Manager: manager, Turns: turns, Orchestrator: orchestrator.NewOrchestrator(runner), Registry: reg, Resolver: resolver, Library: contextengine.NewLibrary(t.TempDir()), Trust: sessionmanager.NewTrustStore(home), Proof: p, Events: bus, Home: home, TempDir: t.TempDir(), ScratchDir: t.TempDir()}
	attachEvalRuntimeTestGit(t, db, &scoreOpts, &runtimeOpts)
	scoring, e := skillevalscore.New(scoreOpts)
	if e != nil {
		t.Fatal(e)
	}
	runtimeOpts.Scoring = scoring
	r, e := NewRuntime(ctx, runtimeOpts)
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
func TestRuntimeSourceInvalidTargetSettlesDurablyWithoutGitOrAgent(t *testing.T) {
	r, u, ws := evalRuntimeFixture(t)
	v, e := r.Start(context.Background(), u, ws.ID, skillmodel.StartSkillEvalReq{Mode: "score_only", Target: &skillmodel.EvalTarget{Kind: "path"}})
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if e = r.Wait(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	got, e := r.Get(ctx, u, v.ID)
	if e != nil || got.Status != skillmodel.EvalError || got.Error == nil || !strings.Contains(*got.Error, "target.path is required for kind=path") {
		t.Fatal(got, e)
	}
	var count int
	if e = r.o.Store.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions`).Scan(&count); e != nil || count != 0 {
		t.Fatal(count, e)
	}
	if e = r.o.Store.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM notifications WHERE source_key=?`, "skilleval:"+v.ID).Scan(&count); e != nil || count != 1 {
		t.Fatal(count, e)
	}
}
func TestRuntimeSourceAdmissionRejectsForeignGoldenBeforeEvalRow(t *testing.T) {
	r, u, ws := evalRuntimeFixture(t)
	other, e := r.o.Workspaces.Create(context.Background(), "Other", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	g, e := r.o.Golden.Create(context.Background(), other.ID, "other", skillmodel.GoldenTaskInput{Name: "private", Prompt: "foreign", Tags: []string{}}, "manual", nil, nil, u.ID)
	if e != nil {
		t.Fatal(e)
	}
	_, e = r.Start(context.Background(), u, ws.ID, skillmodel.StartSkillEvalReq{Mode: "score_only", GoldenTaskID: &g.ID})
	if e == nil || !strings.Contains(e.Error(), "golden task belongs to another workspace") {
		t.Fatal(e)
	}
	var n int
	if e = r.o.Store.Reader.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM skill_evals WHERE workspace_id=?`, ws.ID).Scan(&n); e != nil || n != 0 {
		t.Fatal(n, e)
	}
}
func TestRuntimeCloseFencesAndJoinsAcceptedWorkerBeforeBorrowedStore(t *testing.T) {
	r, u, ws := evalRuntimeFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	r.beforeRun = func() { close(entered); <-release }
	v, e := r.Start(context.Background(), u, ws.ID, skillmodel.StartSkillEvalReq{Mode: "score_only", Target: &skillmodel.EvalTarget{Kind: "path"}})
	if e != nil {
		t.Fatal(e)
	}
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if e = r.Close(ctx); e == nil {
		t.Fatal("Close returned before accepted startup joined")
	}
	if _, e = r.Start(context.Background(), u, ws.ID, skillmodel.StartSkillEvalReq{Mode: "score_only"}); e == nil {
		t.Fatal("closed owner admitted new work")
	}
	close(release)
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	if e = r.Close(ctx2); e != nil {
		t.Fatal(e)
	}
	got, e := r.o.Evals.GetEval(ctx2, v.ID)
	if e != nil || got.Status != skillmodel.EvalCancelled {
		t.Fatal(got.Status, e)
	}
}
