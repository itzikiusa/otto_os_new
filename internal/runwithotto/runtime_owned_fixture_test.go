//go:build !otto_git_plugin_only

package runwithotto

import (
	"context"
	"otto/internal/agentrun"
	"otto/internal/automation"
	"otto/internal/channels"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/findingsrepo"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/improve"
	"otto/internal/issues"
	"otto/internal/meta"
	"otto/internal/notifications"
	"otto/internal/orchestrator"
	"otto/internal/proof"
	"otto/internal/providerresolve"
	"otto/internal/review"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/usage"
	"otto/internal/usage/budget"
	"otto/internal/workgraph"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
	"time"
)

// Concrete owned fixture. No service is replaced by a stage/agent callback.
// Disabled usage is the real offline Engine; no ClickHouse child starts.
func completeRunFixture(t *testing.T, providerCommand string) (*Runtime, Run) {
	t.Helper()
	s, db, run, _ := runFixture(t)
	ctx := context.Background()
	home := t.TempDir()
	data := t.TempDir()
	bus, e := events.NewBus(128)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	sharedProof, e := proof.New(proof.Options{Store: db, Events: bus})
	if e != nil {
		t.Fatal(e)
	}
	s.o.Proof = sharedProof
	s.o.DataDir = data
	gitOptions := gitservice.Options{Environment: []string{"HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}}
	s.o.GitOptions = gitOptions
	registry := meta.NewRegistry(map[string]meta.ProviderOverride{"fixture": {Cmd: providerCommand, Args: []string{}}, "claude": {Cmd: providerCommand, Args: []string{}}}, meta.Host{LookupEnv: func(k string) (string, bool) {
		if k == "HOME" {
			return home, true
		}
		if k == "PATH" {
			return "/usr/bin:/bin", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(db), bus, registry, sessionmanager.Options{Home: home, DataDir: data})
	turns := agentrun.NewService(manager)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := turns.Close(ctx); e != nil {
			t.Error(e)
		}
		if _, _, e := manager.ShutdownForRestart(ctx); e != nil {
			t.Error(e)
		}
	})
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: providerCommand, Home: home, Lifecycle: ctx, ScratchRoot: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(runner.Close)
	orch := orchestrator.NewOrchestrator(runner)
	resolver, e := providerresolve.New(db, registry)
	if e != nil {
		t.Fatal(e)
	}
	producer, e := improve.NewRealProposalProducer(orch)
	if e != nil {
		t.Fatal(e)
	}
	feedback, e := improve.NewFeedbackService(improve.FeedbackOptions{Store: db, Events: bus, Home: home, LibraryRoot: t.TempDir(), Producer: producer})
	if e != nil {
		t.Fatal(e)
	}
	users := identity.New(db)
	ws := workspaces.New(db)
	reviews, e := review.NewRuntime(ctx, review.RuntimeOptions{Reviews: review.NewRepository(db), Users: users, Workspaces: ws, GitStore: s.gitStore, Manager: manager, Runs: turns, Registry: registry, Resolver: resolver, Library: contextengine.NewLibrary(t.TempDir()), Trust: sessionmanager.NewTrustStore(home), Settings: settings.New(db), Events: bus, Findings: findingsrepo.New(db), FindingEvents: findingsrepo.NewEvents(db), Proof: s.o.Proof, Feedback: feedback, Home: home, TempDir: filepath.Join(data, "otto-runs", run.ID, "work", ".owned-review"), GitOptions: gitOptions})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := reviews.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	nr, e := notifications.New(db)
	if e != nil {
		t.Fatal(e)
	}
	ns, e := notifications.NewService(nr, bus)
	if e != nil {
		t.Fatal(e)
	}
	notices, e := automation.NewRunNotices(ctx, automation.RunNoticeOptions{Store: db, Notifications: ns, Events: bus})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(notices.Close)
	roles, e := automation.NewGoalRoles(ctx, automation.GoalRoleOptions{Goals: automation.NewGoalLoopsRepo(db), Manager: manager, Runs: turns, Providers: resolver, Workspaces: ws, Registry: automation.NewGoalRegistry(), ProviderRegistry: registry, TempDir: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(roles.Close)
	goals, e := automation.NewGoalService(ctx, automation.GoalOptions{Roles: roles, Proof: s.o.Proof, Events: bus, Notices: notices, DataDir: data})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(goals.Close)
	nonexistent := filepath.Join(data, "owned-disabled-clickhouse")
	engine := usage.StartEngine(ctx, usage.Config{Enabled: false, ClickHousePath: &nonexistent}, filepath.Join(data, "usage"), usage.EngineOptions{})
	t.Cleanup(func() {
		if e := engine.Close(); e != nil {
			t.Error(e)
		}
	})
	budgets, e := budget.New(db, engine)
	if e != nil {
		t.Fatal(e)
	}
	clients := issues.NewClientPool()
	t.Cleanup(clients.CloseIdleConnections)
	sources, e := NewSources(SourcesOptions{Service: s, Clients: clients})
	if e != nil {
		t.Fatal(e)
	}
	transports := channels.NewTransports(channels.TransportOptions{})
	secretStore := secrets.NewFileStore(home)
	s.o.Secrets = secretStore
	runtime, e := NewRuntime(ctx, RuntimeOptions{Service: s, Sources: sources, Orchestrator: orch, Turns: turns, Manager: manager, Providers: resolver, Reviews: reviews, Goals: goals, Budget: budgets, Events: bus, Workgraph: workgraph.New(workgraph.NewRepo(db), bus), Transports: transports, Secrets: secretStore, Notices: notices})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(runtime.Close)
	return runtime, run
}

func TestActualSharedRuntimeConstructionAndCloseBorrowedLifetime(t *testing.T) {
	r, run := completeRunFixture(t, filepath.Join(t.TempDir(), "must-not-exist"))
	if r.o.Manager.LiveCount() != 0 || r.o.Goals.ActiveLoops() != 0 {
		t.Fatal("constructor spawned work")
	}
	r.Close()
	if _, _, e := r.admit(context.Background()); e == nil {
		t.Fatal("closed runtime admitted work")
	}
	got, e := r.o.Service.repo.Get(context.Background(), run.ID)
	if e != nil || got.ID != run.ID {
		t.Fatal("runtime closed borrowed state", got, e)
	}
	ctx, done, e := r.o.Service.admit(context.Background())
	if e != nil {
		t.Fatal("runtime closed borrowed proof/provision owner", e)
	}
	done()
	if ctx == nil {
		t.Fatal("missing borrowed service context")
	}
	if r.o.Manager.LiveCount() != 0 || r.o.Goals.ActiveLoops() != 0 {
		t.Fatal("Close manufactured child work")
	}
}
