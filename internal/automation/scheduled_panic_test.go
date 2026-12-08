package automation

import (
	"context"
	"otto/internal/agentrun"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
	"time"
)

func TestScheduledWorkerPanicReleasesOwnedClaimBeforePTY(t *testing.T) {
	old, o := scheduledServiceFixture(t)
	old.Close()
	entered := make(chan struct{})
	home := t.TempDir()
	registry := meta.NewRegistry(map[string]meta.ProviderOverride{"panicfixture": {Cmd: filepath.Join(t.TempDir(), "never-executed")}}, meta.Host{LookupEnv: func(k string) (string, bool) { return home, k == "HOME" }, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(o.Tasks.store), o.Events, registry, sessionmanager.Options{Home: home, DataDir: o.DataDir, Isolated: true, PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		close(entered)
		panic("private automation sentinel before any PTY spawn")
	})})
	runs := agentrun.NewService(manager)
	o.Manager = manager
	o.Runs = runs
	service, e := NewScheduledService(context.Background(), o)
	must(t, e)
	t.Cleanup(func() {
		service.Close()
		must(t, runs.Close(context.Background()))
		_, _, e := manager.ShutdownForRestart(context.Background())
		must(t, e)
	})
	task := serviceTask(t, o.Tasks)
	task.Provider = "panicfixture"
	run, e := service.SpawnRun(context.Background(), task, "manual")
	must(t, e)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("private pre-PTY sentinel not reached")
	}
	service.Close()
	if service.ActiveRuns() != 0 {
		t.Fatal("panic retained claim")
	}
	row, e := o.Tasks.GetRun(context.Background(), run.ID)
	must(t, e)
	if row.Status != "running" {
		t.Fatal("source panic row must remain for boot reap", row)
	}
}
