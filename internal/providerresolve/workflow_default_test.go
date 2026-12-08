package providerresolve

import (
	"context"
	"otto/internal/settings"
	"otto/internal/workspaces"
	"testing"
)

func TestWorkflowDefaultIgnoresGlobalReadErrorWithoutLosingWorkspace(t *testing.T) {
	r, store, registry := fixture(t)
	ctx := context.Background()
	if e := settings.New(store).Put(ctx, settings.DefaultProviderKey, []byte(`"unterminated`)); e == nil {
		t.Fatal("invalid settings write unexpectedly accepted")
	}
	// Import/corruption fixture bypasses writer validation; never actual user data.
	if _, e := store.Writer.ExecContext(ctx, "INSERT INTO settings(key,value_json) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json", settings.DefaultProviderKey, `"unterminated`); e != nil {
		t.Fatal(e)
	}
	ws := workspaces.Workspace{Settings: map[string]any{"default_provider": "codex"}}
	if got := r.ResolveDefaultIgnoringSettingsError(ctx, &ws); got != "codex" {
		t.Fatal(got)
	}
	if got := r.ResolveDefaultIgnoringSettingsError(ctx, nil); got != "claude" {
		t.Fatal(got)
	}
	all := registry.Names()
	registry.SetDisabled([]string{"codex"})
	if got := r.ResolveDefaultIgnoringSettingsError(ctx, &ws); got != "claude" {
		t.Fatal(got)
	}
	registry.SetDisabled(all)
	if got := r.ResolveDefaultIgnoringSettingsError(ctx, &ws); got != "claude" {
		t.Fatal(got)
	}
}
