package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/agentrun"
	"otto/internal/channels"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/orchestrator"
	"otto/internal/productrepo"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/swarm"
	"otto/internal/swarm/control"
	"otto/internal/swarmrepo"
	"otto/internal/usage"
	"otto/internal/usage/budget"
	"otto/internal/workspaces"
)

func hostFixture(t *testing.T) (HostOptions, *state.Store) {
	t.Helper()
	ctx := context.Background()
	data, home := t.TempDir(), t.TempDir()
	store, e := featureTemplate.Clone(ctx, data)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	bus, _ := events.NewBus(32)
	t.Cleanup(bus.Close)
	absent := filepath.Join(data, "must-never-execute")
	env := func(key string) (string, bool) {
		switch key {
		case "HOME", "USERPROFILE":
			return home, true
		case "SHELL":
			return absent, true
		case "PATH":
			return "", true
		default:
			return "", false
		}
	}
	overrides := map[string]meta.ProviderOverride{}
	for _, name := range []string{"claude", "codex", "agy", "shell"} {
		overrides[name] = meta.ProviderOverride{Cmd: absent, Args: []string{}, ResumeArgs: []string{}}
	}
	providers := meta.NewRegistry(overrides, meta.Host{LookupEnv: env, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(store), bus, providers, sessionmanager.Options{DataDir: data, Home: home, Isolated: true, PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		panic("nonprocess Swarm fixture reached native boundary")
	})})
	t.Cleanup(func() { manager.ShutdownForRestart(context.Background()) })
	turns := agentrun.NewService(manager)
	t.Cleanup(func() { turns.Close(context.Background()) })
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: absent, Home: home, Env: [][2]string{{"HOME", home}, {"PATH", ""}, {"SHELL", absent}}, Lifecycle: ctx})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(runner.Close)
	engine := usage.StartEngine(ctx, usage.Config{Enabled: false}, data, usage.EngineOptions{Locate: func(*string) (string, error) { return absent, errors.New("private engine not installed") }})
	t.Cleanup(func() { engine.Close() })
	budgets, e := budget.New(store, engine)
	if e != nil {
		t.Fatal(e)
	}
	repo := swarmrepo.New(store)
	controls := control.New()
	service, e := swarm.NewService(swarm.ServiceOptions{Store: store, Repository: repo, Control: controls, Home: &home})
	if e != nil {
		t.Fatal(e)
	}
	library := contextengine.NewLibrary(t.TempDir())
	contexts, e := contextengine.New(contextengine.Options{Library: library, ContextRoot: filepath.Join(data, "context"), Env: env})
	if e != nil {
		t.Fatal(e)
	}
	return HostOptions{Store: store, Repository: repo, Service: service, Control: controls, Manager: manager, Turns: turns, Events: bus, Providers: providers, Secrets: secrets.NewFileStore(t.TempDir()), Transports: channels.NewTransports(channels.TransportOptions{}), Orchestrator: orchestrator.NewOrchestrator(runner), Library: library, Contexts: contexts, Products: productrepo.New(store), Usage: engine, Budgets: budgets, DataDir: data, Home: home, TempDir: t.TempDir(), LookupEnv: env}, store
}
func TestConcreteHostBindsActualAuthoritiesAndCapturedRoots(t *testing.T) {
	options, store := hostFixture(t)
	host, e := NewHost(context.Background(), options)
	if e != nil {
		t.Fatal(e)
	}
	defer host.Close()
	names := host.AvailableProviders()
	for _, name := range names {
		if name == "shell" {
			t.Fatal("plain shell offered as agent")
		}
	}
	if len(names) != 3 {
		t.Fatal(names)
	}
	if blocked, _ := host.BudgetBlocked(context.Background(), "workspace"); blocked {
		t.Fatal("unconfigured real budget blocked")
	}
	root := filepath.Join(options.Home, ".claude", "projects", "-private-cwd")
	if e = os.MkdirAll(root, 0700); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(root, "private-session.jsonl")
	if e = os.WriteFile(path, []byte("private bytes"), 0600); e != nil {
		t.Fatal(e)
	}
	if host.TranscriptLen("/private/cwd", "private-session") != 13 {
		t.Fatal("host transcript root diverged")
	}
	if host.SessionUsageTotals(context.Background(), "absent", nil) != nil {
		t.Fatal("offline engine invented totals")
	}
	// Identical specs in a different live registry are still another authority.
	changed := options
	changed.Providers = meta.NewRegistry(nil, meta.Host{LookupEnv: options.LookupEnv, ResolvesOnPath: func(string) bool { return false }})
	if _, e = NewHost(context.Background(), changed); e == nil {
		t.Fatal("foreign registry")
	}
	changed = options
	foreignContexts, e := contextengine.New(contextengine.Options{Library: contextengine.NewLibrary(t.TempDir()), ContextRoot: filepath.Join(t.TempDir(), "context"), Env: options.LookupEnv})
	if e != nil {
		t.Fatal(e)
	}
	changed.Contexts = foreignContexts
	if _, e = NewHost(context.Background(), changed); e == nil {
		t.Fatal("foreign context library")
	}
	changed = options
	changed.Home = t.TempDir()
	if _, e = NewHost(context.Background(), changed); e == nil {
		t.Fatal("foreign manager home")
	}
	changed = options
	changed.Store = nil
	if _, e = NewHost(context.Background(), changed); e == nil {
		t.Fatal("missing state")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = NewHost(ctx, options); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if !options.Repository.UsesStore(store) {
		t.Fatal("source repository changed")
	}
}
