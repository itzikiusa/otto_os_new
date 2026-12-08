package providerresolve

import (
	"context"
	"otto/internal/meta"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
)

func TestProviderResolverDependenciesMatchActualBothRepositoriesAndRegistry(t *testing.T) {
	ctx := context.Background()
	a, e := state.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	b, e := state.Open(ctx, filepath.Join(t.TempDir(), "b.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	host := meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }}
	reg := meta.NewRegistry(nil, host)
	other := meta.NewRegistry(nil, host)
	r, e := New(a, reg)
	if e != nil {
		t.Fatal(e)
	}
	var absent *Resolver
	if !r.DependenciesMatch(a, reg) || r.DependenciesMatch(b, reg) || r.DependenciesMatch(a, other) || r.DependenciesMatch(nil, reg) || absent.DependenciesMatch(a, reg) {
		t.Fatal("foreign resolver authority")
	}
	split := &Resolver{settings: settings.New(b), workspaces: workspaces.New(a), providers: reg}
	if split.DependenciesMatch(a, reg) {
		t.Fatal("settings identity unobserved")
	}
}
