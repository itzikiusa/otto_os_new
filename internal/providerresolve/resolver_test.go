package providerresolve

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/state/testfixture"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

var fixtures *testfixture.Pool

func TestMain(m *testing.M) {
	root, e := os.MkdirTemp("", "otto-providerresolve-tests-")
	if e != nil {
		panic(e)
	}
	fixtures, e = testfixture.New(context.Background(), root)
	if e != nil {
		panic(e)
	}
	code := m.Run()
	_ = fixtures.Close()
	_ = os.RemoveAll(root)
	os.Exit(code)
}
func fixture(t *testing.T) (*Resolver, *state.Store, *meta.Registry) {
	t.Helper()
	store, _, e := fixtures.Clone(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = store.Close() })
	registry := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	resolver, e := New(store, registry)
	if e != nil {
		t.Fatal(e)
	}
	return resolver, store, registry
}
func ptr(s string) *string { return &s }
func TestSourceProviderSelectionPrecedenceAndDisabledDefaults(t *testing.T) {
	r, store, registry := fixture(t)
	ctx := context.Background()
	repo := settings.New(store)
	if e := repo.Put(ctx, settings.DefaultProviderKey, []byte(`"codex"`)); e != nil {
		t.Fatal(e)
	}
	ws := workspaces.Workspace{Settings: map[string]any{"default_provider": " agy "}}
	got, e := r.Resolve(ctx, &ws, nil)
	if e != nil || got != "agy" {
		t.Fatal(got, e)
	}
	registry.SetDisabled([]string{"agy"})
	got, e = r.Resolve(ctx, &ws, nil)
	if e != nil || got != "codex" {
		t.Fatal(got, e)
	}
	registry.SetDisabled([]string{"agy", "codex"})
	got, e = r.Resolve(ctx, &ws, ptr(" codex "))
	if e != nil || got != "codex" {
		t.Fatal("explicit disabled provider must be honored", got, e)
	}
	got, e = r.Resolve(ctx, &ws, ptr(" unknown-provider "))
	if e != nil || got != "unknown-provider" {
		t.Fatal("explicit provider resolution must not invent validation", got, e)
	}
	registry.SetDisabled(nil)
	registry.SetDisabled(registry.Names())
	got, e = r.Resolve(ctx, nil, nil)
	if e != nil || got != "claude" {
		t.Fatal("empty enabled set source fallback", got, e)
	}
}
func TestGlobalSettingShapeAndRealReadErrors(t *testing.T) {
	r, store, _ := fixture(t)
	ctx := context.Background()
	repo := settings.New(store)
	for _, raw := range []string{`null`, `true`, `{}`, `1`, `[]`} {
		if e := repo.Put(ctx, settings.DefaultProviderKey, []byte(raw)); e != nil {
			t.Fatal(e)
		}
		got, e := r.GlobalDefaultProvider(ctx)
		if e != nil || got != "" {
			t.Fatal(raw, got, e)
		}
	}
	_, e := store.Writer.Exec(`UPDATE settings SET value_json='{' WHERE key=?`, settings.DefaultProviderKey)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Resolve(ctx, nil, nil); e == nil {
		t.Fatal("settings error swallowed")
	}
	var logs bytes.Buffer
	r.logger = slog.New(slog.NewTextHandler(&logs, nil))
	if got := r.ResolveOrFallback(ctx, nil, nil, "db_assist"); got != "claude" || !strings.Contains(logs.String(), "db_assist") || !strings.Contains(logs.String(), "provider resolution failed") {
		t.Fatal(got, logs.String())
	}
}
func TestExplicitRequestShortCircuitsWorkspaceAndSettingsIO(t *testing.T) {
	r, store, _ := fixture(t)
	if e := store.Close(); e != nil {
		t.Fatal(e)
	}
	for _, resolve := range []func() (string, error){func() (string, error) { return r.Resolve(context.Background(), nil, ptr(" custom ")) }, func() (string, error) { return r.ResolveForWorkspace(context.Background(), "missing", ptr(" custom ")) }} {
		got, e := resolve()
		if e != nil || got != "custom" {
			t.Fatal(got, e)
		}
	}
	if _, e := r.Resolve(context.Background(), nil, ptr("   ")); e == nil {
		t.Fatal("blank request skipped settings read")
	}
}
func TestWorkspaceIDResolutionUsesRealPersistedWorkspaceAndMissingErrors(t *testing.T) {
	r, store, _ := fixture(t)
	ctx := context.Background()
	u, e := identity.New(store).Create(ctx, "resolver-owner", "fixture-hash", "resolver-owner", true)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(store).Create(ctx, "private resolver workspace", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	_, e = store.Writer.Exec(`UPDATE workspaces SET settings_json='{"default_provider":"codex"}' WHERE id=?`, ws.ID)
	if e != nil {
		t.Fatal(e)
	}
	got, e := r.ResolveForWorkspace(ctx, ws.ID, nil)
	if e != nil || got != "codex" {
		t.Fatal(got, e)
	}
	if _, e = r.ResolveForWorkspace(ctx, "missing", nil); e == nil {
		t.Fatal("missing workspace swallowed")
	}
}
