package sessiontranscript_test

import (
	"context"
	"otto/internal/agentpolicy"
	"otto/internal/agentrun"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/sessiontranscript"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
)

func TestActualHostBindingsRejectForeignAuthoritiesAndTypedNil(t *testing.T) {
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "private.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	other, e := state.Open(ctx, filepath.Join(t.TempDir(), "other.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	bus, e := events.NewBus(4)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	foreign, e := events.NewBus(4)
	if e != nil {
		t.Fatal(e)
	}
	defer foreign.Close()
	// No Create/start/submit call exists in this fixture; these constructors own
	// no child process and only their immutable binding is observed.
	newManager := func(selected *state.Store, eventsBus *events.Bus) *sessionmanager.Manager {
		home := t.TempDir()
		absent := filepath.Join(home, "never-execute-provider")
		overrides := map[string]meta.ProviderOverride{}
		for _, name := range []string{"claude", "codex", "agy", "shell"} {
			overrides[name] = meta.ProviderOverride{Cmd: absent, Args: []string{}, ResumeArgs: []string{}}
		}
		registry := meta.NewRegistry(overrides, meta.Host{LookupEnv: func(key string) (string, bool) {
			switch key {
			case "HOME", "USERPROFILE":
				return home, true
			case "SHELL":
				return absent, true
			case "PATH":
				return "", true
			}
			return "", false
		}, ResolvesOnPath: func(string) bool { return false }})
		return sessionmanager.New(sessionsrepo.New(selected), eventsBus, registry, sessionmanager.Options{Home: home, DataDir: t.TempDir(), Isolated: true, PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
			panic("binding-only fixture reached native creation")
		})})
	}
	manager := newManager(store, bus)
	second := newManager(other, foreign)
	policy, e := agentpolicy.New(agentpolicy.Options{Store: store, Events: bus, BootID: "private-boot"})
	if e != nil {
		t.Fatal(e)
	}
	turns := agentrun.NewService(manager)
	defer turns.Close(ctx)
	resolver, e := sessiontranscript.New(sessiontranscript.Options{Manager: manager, Sessions: sessionsrepo.New(store)})
	if e != nil {
		t.Fatal(e)
	}
	if !manager.DependenciesMatch(store, bus) || manager.DependenciesMatch(other, bus) || manager.DependenciesMatch(store, foreign) {
		t.Fatal("manager binding")
	}
	if !policy.DependenciesMatch(store, bus, "private-boot") || policy.DependenciesMatch(other, bus, "private-boot") || policy.DependenciesMatch(store, foreign, "private-boot") || policy.DependenciesMatch(store, bus, "other-boot") {
		t.Fatal("policy binding")
	}
	if !turns.UsesManager(manager) || turns.UsesManager(second) || turns.UsesManager(nil) {
		t.Fatal("turn binding")
	}
	if !resolver.DependenciesMatch(store, manager) || resolver.DependenciesMatch(other, manager) || resolver.DependenciesMatch(store, second) {
		t.Fatal("resolver binding")
	}
	var noManager *sessionmanager.Manager
	var noPolicy *agentpolicy.Service
	var noTurns *agentrun.Service
	var noResolver *sessiontranscript.Resolver
	if noManager.DependenciesMatch(store, bus) || noPolicy.DependenciesMatch(store, bus, "private-boot") || noTurns.UsesManager(manager) || noResolver.DependenciesMatch(store, manager) {
		t.Fatal("typed nil binding")
	}
}
