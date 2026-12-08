package backup

import (
	"context"
	"encoding/json"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/settings"
	"otto/internal/state"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type effectsFixture struct{ calls []string }

func (e *effectsFixture) ReloadProviders(json.RawMessage) { e.calls = append(e.calls, "providers") }
func (e *effectsFixture) SetDisabledProviders([]string) {
	e.calls = append(e.calls, "disabled_providers")
}
func (e *effectsFixture) SetExtraKubeconfigPlugins([]string) {
	e.calls = append(e.calls, "kubeconfig_exec_extra_plugins")
}
func (e *effectsFixture) SetSkipPermissions(bool, json.RawMessage) {
	e.calls = append(e.calls, "agent_skip_permissions")
}
func fixture(t *testing.T) (*Service, *state.Store, string, *effectsFixture) {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	u, e := identity.New(s).Create(ctx, "private-root", "fixture-hash", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	fx := &effectsFixture{}
	svc, e := New(Options{Store: s, Version: "fixture-version", DataDir: t.TempDir(), Effects: fx})
	if e != nil {
		t.Fatal(e)
	}
	return svc, s, u.ID, fx
}

// backup.rs original secret_key_filter: all eight original predicates.
func TestSourceSecretKeyFilter(t *testing.T) {
	for _, k := range []string{"github_token", "api_key", "password", "client_secret", "KEYCHAIN_REF"} {
		if !IsSecretKey(k) {
			t.Fatal(k)
		}
	}
	for _, k := range []string{"default_provider", "pr_review", "network_listener"} {
		if IsSecretKey(k) {
			t.Fatal(k)
		}
	}
}

// backup.rs original scrub_removes_secret_keys_and_redacts_values.
func TestSourceScrubRemovesSecretKeysAndRedactsValues(t *testing.T) {
	v, e := orderedjson.Decode([]byte(`{"default_provider":"claude","github_token":"ghp_supersecret","pr_review":{"agents":[],"password":"also_secret"}}`))
	if e != nil {
		t.Fatal(e)
	}
	out, excluded := ScrubSettings(v.(*orderedjson.Object))
	if _, ok := out.Get("github_token"); ok {
		t.Fatal("top-level secret escaped")
	}
	if !reflect.DeepEqual(excluded, []string{"github_token"}) {
		t.Fatal(excluded)
	}
	if x, _ := out.Get("default_provider"); x != "claude" {
		t.Fatal(x)
	}
	nested, _ := out.Get("pr_review")
	if x, _ := nested.(*orderedjson.Object).Get("password"); x != "[redacted]" {
		t.Fatal(x)
	}
}
func TestActualSettingsImportBackupRestoreAndAudit(t *testing.T) {
	ctx := context.Background()
	svc, store, user, fx := fixture(t)
	values, _ := orderedjson.Decode([]byte(`{"providers":{"fixture":{}},"default_provider":"fixture","github_token":"never-import","disabled_providers":["x"],"agent_skip_permissions":false}`))
	got, e := svc.ImportSettings(ctx, user, values.(*orderedjson.Object))
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := got["github_token"]; ok {
		t.Fatal("secret imported")
	}
	if !reflect.DeepEqual(fx.calls, []string{"providers", "disabled_providers", "agent_skip_permissions"}) {
		t.Fatal(fx.calls)
	}
	if e = settings.New(store).Put(ctx, "existing_secret", json.RawMessage(`"preserved"`)); e != nil {
		t.Fatal(e)
	}
	snapshot, e := svc.StateBackup(ctx, user)
	if e != nil {
		t.Fatal(e)
	}
	if snapshot.BackupFormat != 1 || snapshot.Manifest.DaemonVersion != "fixture-version" || snapshot.Manifest.MigrationLevel == "unknown" {
		t.Fatal(snapshot.Manifest)
	}
	if _, ok := snapshot.Settings.Get("existing_secret"); ok {
		t.Fatal("backup leaked secret")
	}
	if e = svc.RestoreSettings(ctx, user, snapshot, false); e == nil || !strings.Contains(e.Error(), `state restore requires { "confirm": true }`) {
		t.Fatal(e)
	}
	snapshot.Settings.Set("restored", true)
	snapshot.Settings.Set("new_password", "forbidden")
	if e = svc.RestoreSettings(ctx, user, snapshot, true); e != nil {
		t.Fatal(e)
	}
	raw, e := settings.New(store).Get(ctx, "existing_secret")
	if e != nil || string(raw) != `"preserved"` {
		t.Fatal(string(raw), e)
	}
	raw, _ = settings.New(store).Get(ctx, "new_password")
	if raw != nil {
		t.Fatal("restore imported secret")
	}
	var n int
	if e = store.Reader.QueryRowContext(ctx, "SELECT count(*) FROM audit_log WHERE action IN ('settings.import','state.backup','state.restore')").Scan(&n); e != nil || n != 3 {
		t.Fatal(n, e)
	}
}

func TestRequiredLiveEffectsRejectsTypedNil(t *testing.T) {
	_, store, _, _ := fixture(t)
	var absent *effectsFixture
	if _, err := New(Options{Store: store, DataDir: t.TempDir(), Effects: absent}); err == nil {
		t.Fatal("typed nil effects accepted despite required live registry bindings")
	}
}
