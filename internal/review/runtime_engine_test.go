//go:build otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"os"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/findingsrepo"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/proof"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These engine tests deliberately hold the actual reviewer semaphore. A command
// path which does not exist is an additional stop: no child runs in this suite.
func newReviewRuntimeFixture(t *testing.T, custom ...any) (*Runtime, RunReviewRequest, *ReviewerPool) {
	t.Helper()
	reviews, store := reviewRepo(t)
	ctx := context.Background()
	home, root := t.TempDir(), t.TempDir()
	users := identity.New(store)
	user, e := users.Create(ctx, "root", "private-unused-hash", "Root", true)
	must(t, e)
	workspacesRepo := workspaces.New(store)
	ws, e := workspacesRepo.Create(ctx, "Owned", root, user.ID)
	must(t, e)
	_, e = store.Writer.ExecContext(ctx, `INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('owned-repo',?,'Owned',?,'2026-01-01T00:00:00Z')`, ws.ID, root)
	must(t, e)
	bus, e := events.NewBus(128)
	must(t, e)
	t.Cleanup(bus.Close)
	overrides := any(map[string]meta.ProviderOverride{"fixture": {Cmd: filepath.Join(root, "must-not-exist")}})
	if len(custom) > 0 {
		overrides = custom[0]
	}
	registry := meta.NewRegistry(overrides, meta.Host{LookupEnv: func(k string) (string, bool) {
		if k == "HOME" {
			return home, true
		}
		if k == "PATH" {
			return "/usr/bin:/bin", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(store), bus, registry, sessionmanager.Options{Home: home, DataDir: t.TempDir()})
	runs := agentrun.NewService(manager)
	t.Cleanup(func() {
		must(t, runs.Close(context.Background()))
		_, _, e := manager.ShutdownForRestart(context.Background())
		must(t, e)
	})
	resolver, e := providerresolve.New(store, registry)
	must(t, e)
	proofs, e := proof.New(proof.Options{Store: store, Events: bus})
	must(t, e)
	pool := NewReviewerPool(1)
	feedback, _ := reviewFeedbackAuthority(t, store, bus, home)
	runtime, e := NewRuntime(ctx, RuntimeOptions{Reviews: reviews, Users: users, Workspaces: workspacesRepo, GitStore: gitservice.NewStore(store), Manager: manager, Runs: runs, Registry: registry, Resolver: resolver, Library: contextengine.NewLibrary(t.TempDir()), Trust: sessionmanager.NewTrustStore(home), Settings: settings.New(store), Events: bus, Findings: findingsrepo.New(store), FindingEvents: findingsrepo.NewEvents(store), Proof: proofs, Feedback: feedback, Home: home, TempDir: t.TempDir(), Pool: pool, GitOptions: gitservice.Options{GitBinary: filepath.Join(root, "git-must-not-exist")}})
	must(t, e)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		must(t, runtime.Close(ctx))
	})
	v, e := reviews.CreateReview(ctx, "owned-repo", 7)
	must(t, e)
	cfg := WorkflowReviewConfig("fixture", []string{"fixture"}, []string{"alpha-fixture", "beta-fixture", "gamma-fixture"})
	cfg.Summarizer.Provider = "fixture"
	return runtime, RunReviewRequest{ReviewID: v.ID, RepoID: "owned-repo", WorkspaceID: ws.ID, RepoPath: root, DiffText: "--- a/a.rs\n+++ b/a.rs\n@@ -1 +1 @@\n-old\n+new\n", ConfigOverride: &cfg}, pool
}
func TestRuntimeRegistersEveryCancelBeforeAnyQueuedReviewerRuns(t *testing.T) {
	r, req, pool := newReviewRuntimeFixture(t)
	release, e := pool.Acquire(context.Background())
	must(t, e)
	defer release()
	done := make(chan error, 1)
	go func() { done <- r.RunReview(context.Background(), req) }()
	deadline := time.Now().Add(3 * time.Second)
	for !(r.agentRegistered(req.ReviewID, 0) && r.agentRegistered(req.ReviewID, 1) && r.agentRegistered(req.ReviewID, 2)) {
		if !time.Now().Before(deadline) {
			t.Fatal("all real cancel registrations must precede queued execution")
		}
		time.Sleep(time.Millisecond)
	}
	must(t, r.Cancel(context.Background(), req.ReviewID))
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled parked reviewers did not join")
	}
	row, e := r.o.Reviews.GetReview(context.Background(), req.ReviewID)
	must(t, e)
	if row.Status != ReviewCancelled || len(row.Comments) != 0 || r.o.Manager.LiveCount() != 0 {
		t.Fatal(row)
	}
	for i := range 3 {
		if r.agentRegistered(req.ReviewID, uint64(i)) {
			t.Fatal("cancel registration leaked", i)
		}
	}
}
func TestRuntimeCloseFencesNewRunsAndJoinsParkedOwnedRun(t *testing.T) {
	r, req, pool := newReviewRuntimeFixture(t)
	release, e := pool.Acquire(context.Background())
	must(t, e)
	defer release()
	done := make(chan error, 1)
	go func() { done <- r.RunReview(context.Background(), req) }()
	deadline := time.Now().Add(3 * time.Second)
	for !r.agentRegistered(req.ReviewID, 0) {
		if !time.Now().Before(deadline) {
			t.Fatal("review did not reach owned queue")
		}
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	must(t, r.Close(ctx))
	select {
	case <-done:
	default:
		t.Fatal("Close returned before owned run joined")
	}
	if e := r.RunReview(context.Background(), req); e == nil || !strings.Contains(e.Error(), "closed") {
		t.Fatal("late run admitted", e)
	}
	if r.o.Manager.LiveCount() != 0 {
		t.Fatal("private unit suite unexpectedly spawned")
	}
	if e := r.Cancel(context.Background(), req.ReviewID); e == nil || !strings.Contains(e.Error(), "closed") {
		t.Fatal("Cancel accepted after lifetime close", e)
	}
}
func TestRuntimeDiffWriteFailureSettlesBeforeAnyAgent(t *testing.T) {
	r, req, _ := newReviewRuntimeFixture(t)
	blocked := filepath.Join(t.TempDir(), "not-dir")
	must(t, os.WriteFile(blocked, []byte("owned"), 0600))
	r.o.TempDir = blocked
	e := r.RunReview(context.Background(), req)
	if e == nil || !strings.Contains(e.Error(), "Couldn't write the diff for the reviewers") {
		t.Fatal(e)
	}
	row, e := r.o.Reviews.GetReview(context.Background(), req.ReviewID)
	must(t, e)
	if row.Status != ReviewError || r.o.Manager.LiveCount() != 0 {
		t.Fatal(row)
	}
}
