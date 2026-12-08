package skillreview

import (
	"context"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/orchestrator"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runtimeFixture(t *testing.T, hooks ...sessionmanager.PreSpawnHook) (*Runtime, identity.User, workspaces.Workspace) {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	users := identity.New(s)
	u, e := users.Create(ctx, "root", "private-unused-hash", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	work := workspaces.New(s)
	ws, e := work.Create(ctx, "Private", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(128)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	home := t.TempDir()
	reg := meta.NewRegistry(map[string]meta.ProviderOverride{"fixture": {Cmd: filepath.Join(t.TempDir(), "no-child")}}, meta.Host{LookupEnv: func(k string) (string, bool) {
		if k == "HOME" {
			return home, true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	var hook sessionmanager.PreSpawnHook
	if len(hooks) > 0 {
		hook = hooks[0]
	}
	manager := sessionmanager.New(sessionsrepo.New(s), bus, reg, sessionmanager.Options{Home: home, DataDir: t.TempDir(), PreSpawnHook: hook})
	turns := agentrun.NewService(manager)
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(t.TempDir(), "no-cli"), Home: home, Lifecycle: ctx})
	if e != nil {
		t.Fatal(e)
	}
	if len(hooks) > 0 {
		runner.Close()
	} // Private failure fixtures cannot launch a summarizer child.
	t.Cleanup(func() { turns.Close(ctx); manager.ShutdownForRestart(ctx); runner.Close() })
	resolver, e := providerresolve.New(s, reg)
	if e != nil {
		t.Fatal(e)
	}
	lib := contextengine.NewLibrary(t.TempDir())
	r, e := NewRuntime(ctx, RuntimeOptions{Store: s, Reviews: skillrepo.NewReviews(s), Workspaces: work, Roles: access.NewRoleChecker(s), Manager: manager, Turns: turns, Orchestrator: orchestrator.NewOrchestrator(runner), Registry: reg, Resolver: resolver, Library: lib, Trust: sessionmanager.NewTrustStore(home), Events: bus, Home: home, TempDir: t.TempDir()})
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
func TestRuntimeStaticReviewUsesRealPackageRepositoryAndEventsWithoutChild(t *testing.T) {
	r, u, ws := runtimeFixture(t)
	dir, _ := r.o.Library.SkillDir("fixture")
	write(t, filepath.Join(dir, "SKILL.md"), "---\nname: fixture\ndescription: Use when writing a fixture\n---\n# Steps\nRead input.\n")
	sub := r.o.Events.Subscribe()
	defer sub.Close()
	v, e := r.Start(context.Background(), u, ws.ID, skillmodel.StartSkillReviewReq{SkillName: "fixture", AgentMode: "static", Instructions: "  private instructions  ", Providers: []string{"fixture"}})
	if e != nil {
		t.Fatal(e)
	}
	if v.AgentMode != "static" || v.Instructions != "private instructions" {
		t.Fatalf("%+v", v)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if e = r.Wait(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	got, e := r.o.Reviews.Get(ctx, v.ID)
	if e != nil {
		t.Fatal(e)
	}
	if got.Status != "done" || got.StaticReport == nil || len(got.Agents) != 0 || got.Summary != nil {
		t.Fatalf("%+v", got)
	}
	var n int
	if e = r.o.Store.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions`).Scan(&n); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	var statuses []string
	for len(statuses) < 2 {
		item, e := sub.Recv(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if ev, ok := item.(events.SkillReviewUpdated); ok && ev.ReviewID == v.ID {
			statuses = append(statuses, ev.Status)
		}
	}
	if strings.Join(statuses, ",") != "running,done" {
		t.Fatal(statuses)
	}
}
func TestRuntimeCloseFencesAndJoinsAcceptedStaticPreparation(t *testing.T) {
	r, u, ws := runtimeFixture(t)
	dir, _ := r.o.Library.SkillDir("fixture")
	write(t, filepath.Join(dir, "SKILL.md"), "fixture")
	entered, release := make(chan struct{}), make(chan struct{})
	r.beforeRun = func() { close(entered); <-release }
	v, e := r.Start(context.Background(), u, ws.ID, skillmodel.StartSkillReviewReq{SkillName: "fixture"})
	if e != nil {
		t.Fatal(e)
	}
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if e = r.Close(ctx); e == nil {
		t.Fatal("Close returned while accepted worker held")
	}
	if _, e = r.Start(context.Background(), u, ws.ID, skillmodel.StartSkillReviewReq{SkillName: "fixture"}); e == nil {
		t.Fatal("closed owner admitted")
	}
	close(release)
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	if e = r.Close(ctx2); e != nil {
		t.Fatal(e)
	}
	got, e := r.o.Reviews.Get(ctx2, v.ID)
	if e != nil || got.Status != "cancelled" {
		t.Fatal(got.Status, e)
	}
	if _, e = r.o.Store.Reader.ExecContext(ctx2, `SELECT 1`); e != nil {
		t.Fatal("borrowed store closed", e)
	}
}
