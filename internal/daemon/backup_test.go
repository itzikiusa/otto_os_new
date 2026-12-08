package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectioncmd"
	"otto/internal/connectionshttp"
	"otto/internal/connectionsrepo"
	"otto/internal/identity"
	"otto/internal/k8s"
	"otto/internal/meta"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/vault"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type backupHostFixture struct {
	store     *state.Store
	tokens    *auth.Repo
	policy    authRoutePolicy
	providers *meta.Registry
	vault     *vault.Engine
	profiles  connectionshttp.ProfileExporter
	options   backupHostOptions
	token     string
}

func newBackupHostFixture(t *testing.T) *backupHostFixture {
	t.Helper()
	ctx := context.Background()
	s, err := featureFixtureStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	u, err := identity.New(s).Create(ctx, "backup-private-owner", "fixture", "Owner", true)
	if err != nil {
		t.Fatal(err)
	}
	tokens := auth.New(s)
	token, err := tokens.Issue(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(k string) (string, bool) {
		switch k {
		case "HOME":
			return home, true
		case "SHELL":
			return "/bin/sh", true
		default:
			return "", false
		}
	}, ResolvesOnPath: func(string) bool { return false }})
	v, err := vault.New(ctx, s, vault.Options{Home: &home, DisableWatch: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Close)
	profiles, err := connectionshttp.New(connectionshttp.Options{Repo: connectionsrepo.New(s), Secrets: secrets.NewFileStore(t.TempDir()), Policy: connectionshttp.NewPolicy(s), Resolve: func(r *http.Request) (auth.Context, error) {
		return tokens.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Validate: connectioncmd.Validate})
	if err != nil {
		t.Fatal(err)
	}
	cache := access.NewGrantCache()
	return &backupHostFixture{store: s, tokens: tokens, policy: authRoutePolicy{store: s, grants: access.NewGrantsRepo(s).WithCache(cache)}, providers: providers, vault: v, profiles: profiles.(connectionshttp.ProfileExporter), token: token, options: backupHostOptions{Home: home, Version: "private-backup-fixture", GitBinary: filepath.Join(t.TempDir(), "git-must-not-run"), Environment: []string{"HOME=" + home, "PATH="}, InvalidateGrants: cache.Clear}}
}
func (f *backupHostFixture) compose(t *testing.T) *backupRuntime {
	t.Helper()
	r, err := composeBackup(context.Background(), f.store, f.tokens, f.policy, f.providers, f.vault, f.profiles, f.options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func TestBackupHostActualSettingsEffectsAndBorrowedOwners(t *testing.T) {
	f := newBackupHostFixture(t)
	r := f.compose(t)
	if r.profiles != f.profiles || r.vault != f.vault {
		t.Fatal("borrowed original profile/Vault identity changed")
	}
	w := call(t, r, "POST", "/api/v1/settings/import", `{"settings":{"providers":{"private-fixture":{"cmd":"fixture-provider","args":[]}},"disabled_providers":["claude"],"agent_skip_permissions":false}}`, f.token, nil)
	status(t, w, 200)
	if p, ok := f.providers.ProgramFor("private-fixture"); !ok || p != "fixture-provider" {
		t.Fatal("actual live registry was not reloaded", p, ok)
	}
	if !reflect.DeepEqual(f.providers.DisabledNames(), []string{"claude"}) {
		t.Fatal(f.providers.DisabledNames())
	}
	if f.providers.SkipPermissions() {
		t.Fatal("actual live skip-permission setting unchanged")
	}
	w = call(t, r, "GET", "/api/v1/state/backup", "", f.token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "private-backup-fixture") {
		t.Fatal(w.Body.String())
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Reader.Ping(); err != nil {
		t.Fatal("borrowed Store closed", err)
	}
	if _, err := f.vault.List(context.Background(), "unused-private-workspace"); err != nil {
		t.Fatal("borrowed Vault closed", err)
	}
}

func TestBackupHostSourceRootAndCredentialGuards(t *testing.T) {
	f := newBackupHostFixture(t)
	r := f.compose(t)
	status(t, call(t, r, "GET", "/api/v1/settings/export", "", "", nil), 401)
	member, err := identity.New(f.store).Create(context.Background(), "backup-admin", "fixture", "Admin", false)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.policy.grants.SetGrants(context.Background(), member.ID, []access.Grant{{Feature: access.Settings, Capability: access.Admin}}); err != nil {
		t.Fatal(err)
	}
	token, err := f.tokens.Issue(context.Background(), member.ID)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, r, "POST", "/api/v1/settings/import", `{"settings":false}`, token, nil), 422)
	status(t, call(t, r, "POST", "/api/v1/settings/import", `{"settings":{}}`, token, nil), 403)
	status(t, call(t, r, "GET", "/api/v1/state/connections/export/formats", "", token, nil), 403)
	head := call(t, r, "HEAD", "/api/v1/state/backup", "", f.token, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 {
		t.Fatal("HEAD body written")
	}
}

func TestBackupHostAcceptedReadUnblockedAndClosedBodiesUntouched(t *testing.T) {
	f := newBackupHostFixture(t)
	r := f.compose(t)
	body := newUsageStalledBody()
	req := httptest.NewRequest("POST", "/api/v1/settings/import", nil)
	req.Body = body
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+f.token)
	done := make(chan struct{})
	go func() { r.ServeHTTP(httptest.NewRecorder(), req); close(done) }()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		t.Fatal("accepted decoder did not read")
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("accepted body did not unblock")
	}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not join")
	}
	rejected := newUsageStalledBody()
	req.Body = rejected
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	usageBodyUntouched(t, rejected)
	if err := f.store.Reader.Ping(); err != nil {
		t.Fatal(err)
	}
}

func TestBackupHostRequiredFactsAndValidationMarker(t *testing.T) {
	f := newBackupHostFixture(t)
	if r, err := composeBackup(nil, f.store, f.tokens, f.policy, f.providers, f.vault, f.profiles, f.options); err == nil || r != nil {
		t.Fatal("nil parent accepted", err)
	}
	opts := f.options
	opts.Home = ""
	if r, err := composeBackup(context.Background(), f.store, f.tokens, f.policy, f.providers, f.vault, f.profiles, opts); err == nil || r != nil {
		t.Fatal("missing captured HOME accepted", err)
	}
	dir, err := ownedStateDirectory(context.Background(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if r, err := composeBackup(context.Background(), f.store, f.tokens, f.policy, f.providers, f.vault, f.profiles, f.options); err == nil || r != nil {
		t.Fatal("validation-only profile activated", err)
	}
}

func TestBackupHostLiveKubeconfigEffects(t *testing.T) {
	f := newBackupHostFixture(t)
	r := f.compose(t)
	t.Cleanup(func() { k8s.SetExtraPlugins(nil) })
	w := call(t, r, "POST", "/api/v1/settings/import", `{"settings":{"kubeconfig_exec_plugins":["otto-private-auth-fixture"]}}`, f.token, nil)
	status(t, w, 200)
	if err := k8s.CheckExecCommand("otto-private-auth-fixture"); err != nil {
		t.Fatal("actual kubeconfig policy not updated", err)
	}
}
