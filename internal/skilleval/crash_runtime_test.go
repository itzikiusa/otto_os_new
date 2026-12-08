//go:build otto_skilleval_runtime && !otto_git_plugin_only

package skilleval

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/proof"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/skillevalcore"
	"otto/internal/skillevalscore"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// ROOT ONLY child lane: no agent/Git is started. The parent kills this actual
// test process with its own SQLite pools still open after durable admission.
func TestSkillEvalRetryAdmissionChildProcess(t *testing.T) {
	root := os.Getenv("OTTO_TEST_SKILL_EVAL_CRASH_ROOT")
	if root == "" {
		t.Skip("root-only crash helper")
	}
	ctx := context.Background()
	raw, e := os.ReadFile(filepath.Join(root, "ids.json"))
	if e != nil {
		t.Fatal(e)
	}
	var ids [2]string
	if e = json.Unmarshal(raw, &ids); e != nil {
		t.Fatal(e)
	}
	db, e := state.Open(ctx, filepath.Join(root, "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	repo := skillrepo.NewEvals(db)
	it, e := repo.GetIteration(ctx, ids[1])
	if e != nil {
		t.Fatal(e)
	}
	pending := it.Agents[0]
	pending.Status = "pending"
	ok, e := repo.BeginValidationRetry(ctx, ids[0], ids[1], 0, pending)
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	if e = os.WriteFile(filepath.Join(root, "admitted"), []byte(strconv.Itoa(os.Getpid())), 0600); e != nil {
		t.Fatal(e)
	}
	select {}
}

func TestSourceKilledRetryProcessPreservesCommandsAcrossDiskReopen(t *testing.T) {
	if os.Getenv("OTTO_TEST_SKILL_EVAL_RUNTIME") != "1" {
		t.Skip("root-only private process crash/WAL fixture")
	}
	r, _, v, it := ratingFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var seq int
	var name, dbpath string
	if e := r.o.Store.Reader.QueryRowContext(ctx, `PRAGMA database_list`).Scan(&seq, &name, &dbpath); e != nil {
		t.Fatal(e)
	}
	root := filepath.Dir(dbpath)
	if filepath.Base(dbpath) != "state.db" {
		t.Fatal("private fixture database changed", dbpath)
	}
	raw, _ := json.Marshal([2]string{v.ID, it.ID})
	if e := os.WriteFile(filepath.Join(root, "ids.json"), raw, 0600); e != nil {
		t.Fatal(e)
	}
	if e := r.Close(ctx); e != nil {
		t.Fatal(e)
	}
	r.o.Turns.Close(ctx)
	r.o.Manager.ShutdownForRestart(ctx)
	if e := r.o.Store.Close(); e != nil {
		t.Fatal(e)
	}
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command(exe, "-test.run=^TestSkillEvalRetryAdmissionChildProcess$", "-test.v", "-test.timeout=30s")
	cmd.Env = append(os.Environ(), "OTTO_TEST_SKILL_EVAL_CRASH_ROOT="+root)
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	waited := false
	defer func() {
		if !waited {
			_ = cmd.Process.Kill()
			<-done
		}
	}()
	marker := filepath.Join(root, "admitted")
	for {
		if _, e = os.Stat(marker); e == nil {
			break
		}
		select {
		case e := <-done:
			waited = true
			t.Fatal("child exited before admission", e)
		case <-ctx.Done():
			t.Fatal("child did not admit", ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	pid, e := os.ReadFile(marker)
	if e != nil || string(pid) != strconv.Itoa(cmd.Process.Pid) || cmd.Process.Pid == os.Getpid() {
		t.Fatal(string(pid), e)
	}
	if e = cmd.Process.Kill(); e != nil {
		t.Fatal(e)
	}
	if e = <-done; e == nil {
		t.Fatal("killed child succeeded")
	}
	waited = true
	if cmd.ProcessState.Success() {
		t.Fatal("killed child exit")
	}
	db, e := state.Open(ctx, dbpath)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	fresh := reopenCrashRuntime(t, r, db)
	defer func() {
		fresh.Close(context.Background())
		fresh.o.Turns.Close(context.Background())
		fresh.o.Manager.ShutdownForRestart(context.Background())
	}()
	n, e := fresh.o.Evals.FailRunning(ctx, "daemon restarted")
	if e != nil || n != 1 {
		t.Fatal(n, e)
	}
	saved, e := fresh.o.Evals.GetEval(ctx, v.ID)
	if e != nil {
		t.Fatal(e)
	}
	if saved.Status != skillmodel.EvalError || saved.Iterations[0].Scoring.ProofStatus != "pending" || fresh.iterationGate(ctx, saved, saved.Iterations[0]).Allowed {
		t.Fatal(saved)
	}
	assertRatingCommands(t, *saved.Iterations[0].Scoring)
	pending := saved.Iterations[0].Agents[0]
	pending.Status = "pending"
	ok, e := fresh.o.Evals.BeginValidationRetry(ctx, v.ID, it.ID, 0, pending)
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	scores, findings := []float64{}, []skillmodel.EvalFinding{}
	if !skillevalcore.RecordValidationPass(skillevalcore.AgentOutcome{Text: "[]"}, &scores, &findings) {
		t.Fatal("clean output rejected")
	}
	final := skillevalcore.FinishValidation(pending, nil, scores, findings, 1)
	if e = fresh.o.Evals.SetIterAgentAt(ctx, it.ID, 0, final); e != nil {
		t.Fatal(e)
	}
	prior, e := fresh.o.Evals.GetIteration(ctx, it.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = fresh.o.Scoring.PublishValidationRetry(ctx, v.ID, it.ID, prior.Scoring); e != nil {
		t.Fatal(e)
	}
	changed, e := fresh.o.Evals.FinishRunning(ctx, v.ID, skillmodel.EvalDone, nil)
	if e != nil || !changed {
		t.Fatal(changed, e)
	}
	recovered, e := fresh.o.Evals.GetEval(ctx, v.ID)
	if e != nil {
		t.Fatal(e)
	}
	score := recovered.Iterations[0].Scoring
	assertRatingCommands(t, *score)
	if score.ProofStatus == "pending" || score.Review.Score != 100 || recovered.CompositeScore == nil || *recovered.CompositeScore != score.Composite || recovered.BestScore == nil || *recovered.BestScore != score.Composite || !fresh.iterationGate(ctx, recovered, recovered.Iterations[0]).Allowed {
		t.Fatal(recovered)
	}
}

func reopenCrashRuntime(t *testing.T, old *Runtime, db *state.Store) *Runtime {
	t.Helper()
	o := old.o
	bus, e := events.NewBus(64)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	o.Store = db
	o.Events = bus
	o.Evals = skillrepo.NewEvals(db)
	o.Golden = skillrepo.NewGoldenTasks(db)
	o.Matrices = skillrepo.NewMatrices(db)
	o.Workspaces = workspaces.New(db)
	o.Roles = access.NewRoleChecker(db)
	o.Git = gitservice.NewStore(db)
	o.Manager = sessionmanager.New(sessionsrepo.New(db), bus, o.Registry, sessionmanager.Options{Home: o.Home, DataDir: t.TempDir()})
	o.Turns = agentrun.NewService(o.Manager)
	t.Cleanup(func() { o.Turns.Close(context.Background()); o.Manager.ShutdownForRestart(context.Background()) })
	o.Resolver, e = providerresolve.New(db, o.Registry)
	if e != nil {
		t.Fatal(e)
	}
	o.Proof, e = proof.New(proof.Options{Store: db, Events: bus})
	if e != nil {
		t.Fatal(e)
	}
	o.Scoring, e = skillevalscore.New(skillevalscore.Options{Store: db, Evals: o.Evals, Proof: o.Proof, Git: o.Git, Events: bus, GitOptions: o.GitOptions})
	if e != nil {
		t.Fatal(e)
	}
	r, e := NewRuntime(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	return r
}
