package backuphttp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/backup"
	"otto/internal/backup/archive"
	"otto/internal/connectioncmd"
	"otto/internal/connectionshttp"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/vault"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type effects struct{}

func (effects) ReloadProviders(json.RawMessage)          {}
func (effects) SetDisabledProviders([]string)            {}
func (effects) SetExtraKubeconfigPlugins([]string)       {}
func (effects) SetSkipPermissions(bool, json.RawMessage) {}

type fixture struct {
	h            *Handler
	store        *state.Store
	a            auth.Context
	root, member identity.User
	secret       *secrets.FileStore
	dir          string
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	repo := identity.New(store)
	root, e := repo.Create(ctx, "root", "privatehash", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	member, e := repo.Create(ctx, "member", "privatehash", "Member", false)
	if e != nil {
		t.Fatal(e)
	}
	dir, home := t.TempDir(), t.TempDir()
	v, e := vault.New(ctx, store, vault.Options{Home: &home, DisableWatch: true})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { v.Close() })
	engine, e := archive.New(archive.Options{Lifecycle: ctx, Store: store, DataDir: dir, Version: "fixture", Vault: v})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { engine.Close() })
	service, e := backup.New(backup.Options{Store: store, Version: "fixture", DataDir: dir, Effects: effects{}})
	if e != nil {
		t.Fatal(e)
	}
	git := newTestBackupGitSync(t, ctx, engine)
	secret := secrets.NewFileStore(t.TempDir())
	f := &fixture{store: store, root: root, member: member, a: auth.Context{RealUser: root, EffectiveUser: root}, secret: secret, dir: dir}
	connections, e := connectionshttp.New(connectionshttp.Options{Repo: connectionsrepo.New(store), Secrets: secret, Policy: connectionshttp.NewPolicy(store), Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }, Validate: connectioncmd.Validate})
	if e != nil {
		t.Fatal(e)
	}
	f.h, e = New(Options{Lifecycle: ctx, Store: store, Service: service, Archive: engine, GitSync: git, Profiles: connections.(connectionshttp.ProfileExporter), Policy: NewPolicy(store), Resolve: func(*http.Request) (auth.Context, error) {
		if f.a.EffectiveUser.ID == "" {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return f.a, nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { f.h.Close() })
	return f
}
func request(t *testing.T, f *fixture, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

var sourceRoutes = []struct{ method, path string }{{"GET", "/settings/export"}, {"POST", "/settings/import"}, {"GET", "/state/backup"}, {"POST", "/state/restore"}, {"GET", "/state/archive"}, {"POST", "/state/archive/preview"}, {"POST", "/state/archive/restore"}, {"POST", "/state/git/status"}, {"POST", "/state/git/preview"}, {"POST", "/state/git/export"}, {"POST", "/state/git/commit"}, {"POST", "/state/git/sync"}, {"POST", "/state/git/restore/preview"}, {"POST", "/state/git/restore"}, {"GET", "/state/connections/export/formats"}, {"POST", "/state/connections/export"}}

func TestAllSixteenSourceBindingsAuthenticateAndRequireRealSettingsAdmin(t *testing.T) {
	f := setup(t)
	for _, rt := range sourceRoutes {
		if !HandlesHTTP("/api/v1" + rt.path) {
			t.Fatal("missing source binding", rt)
		}
		f.a = auth.Context{}
		if w := request(t, f, rt.method, rt.path, `{}`); w.Code != 401 {
			t.Fatal(rt, w.Code, w.Body.String())
		}
		f.a = auth.Context{RealUser: f.member, EffectiveUser: f.member}
		if w := request(t, f, rt.method, rt.path, `{}`); w.Code != 403 {
			t.Fatal(rt, w.Code, w.Body.String())
		}
	}
}
func TestSourceSettingsOperationsAndRootAfterJSONExtraction(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if e := access.NewGrantsRepo(f.store).SetGrants(ctx, f.member.ID, []access.Grant{{Feature: access.Settings, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	f.a = auth.Context{RealUser: f.member, EffectiveUser: f.member}
	if w := request(t, f, "POST", "/settings/import", `{}`); w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request(t, f, "POST", "/settings/import", `{"settings":{}}`); w.Code != 403 || !strings.Contains(w.Body.String(), "requires root") {
		t.Fatal(w.Code, w.Body.String())
	}
	f.a = auth.Context{RealUser: f.root, EffectiveUser: f.root}
	w := request(t, f, "POST", "/settings/import", `{"settings":{"default_provider":"fixture","token":"do-not-store"}}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), "do-not-store") {
		t.Fatal(w.Code, w.Body.String())
	}
	if raw, e := settings.New(f.store).Get(ctx, "token"); e != nil || raw != nil {
		t.Fatal("secret stored", e)
	}
	w = request(t, f, "GET", "/settings/export", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"export_format":1`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(t, f, "HEAD", "/state/backup", "")
	if w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(t, f, "DELETE", "/settings/export", "")
	if w.Code != 405 || w.Header().Get("Allow") != "GET,HEAD" {
		t.Fatal(w.Code, w.Header())
	}
}
func TestSourceCredentialClassPrecedenceAndReadOnlyShareGates(t *testing.T) {
	f := setup(t)
	sid := "missing-session"
	f.a.ManagedSessionID = &sid
	for _, path := range []string{"/settings/import", "/state/git/status", "/state/connections/export"} {
		w := request(t, f, "POST", path, `{`)
		if w.Code != 403 || !strings.Contains(w.Body.String(), "credential cannot") {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	if w := request(t, f, "GET", "/state/archive", ""); w.Code != 403 || !strings.Contains(w.Body.String(), "reveal or mint") {
		t.Fatal(w.Code, w.Body.String())
	}
	f.a.ManagedSessionID = nil
	f.a.MCPOnly = true
	if w := request(t, f, "GET", "/settings/export", ""); w.Code != 403 || !strings.Contains(w.Body.String(), "mcp-restricted") {
		t.Fatal(w.Code, w.Body.String())
	}
	f.a.MCPOnly = false
	f.a.Scope = &auth.SessionScope{OTPPending: true}
	if w := request(t, f, "GET", "/settings/export", ""); w.Code != 403 || !strings.Contains(w.Body.String(), "email-OTP") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceConnectionExportExplicitSecretsFreshRootAndNoStore(t *testing.T) {
	f := setup(t)
	if e := f.secret.Put("private-ref", "private-fixture-password"); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.Writer.Exec(`INSERT INTO connections(id,name,kind,params_json,secret_ref,created_by,created_at) VALUES('db','DB','mysql','{"host":"db.example.test"}','private-ref',?,'2026-10-24T00:00:00Z')`, f.root.ID); e != nil {
		t.Fatal(e)
	}
	for _, include := range []bool{false, true} {
		body := `{"format":"json","scope":"all","include_passwords":false}`
		if include {
			body = strings.Replace(body, "false", "true", 1)
		}
		w := request(t, f, "POST", "/state/connections/export", body)
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Pragma") != "no-cache" {
			t.Fatal(w.Code, w.Body.String())
		}
		has := strings.Contains(w.Body.String(), "private-fixture-password")
		if has != include || strings.Contains(w.Body.String(), "private-ref") {
			t.Fatal("secret export option not honored")
		}
	}
	if w := request(t, f, "POST", "/state/connections/export", `{"format":"json","scope":"all","passwords":true}`); w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e := f.store.Writer.Exec("UPDATE users SET disabled=1 WHERE id=?", f.root.ID); e != nil {
		t.Fatal(e)
	}
	if w := request(t, f, "GET", "/state/connections/export/formats", ""); w.Code != 403 || !strings.Contains(w.Body.String(), "active root user") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestActualArchiveHTTPPreviewAndConfirmedRestore(t *testing.T) {
	f := setup(t)
	w := request(t, f, "GET", "/state/archive", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var a map[string]any
	if e := json.Unmarshal(w.Body.Bytes(), &a); e != nil {
		t.Fatal(e)
	}
	a["records"] = map[string]any{"settings": []any{map[string]any{"key": "http-restored", "value_json": "true"}}}
	payload, _ := json.Marshal(map[string]any{"archive": a, "conflicts": "abort"})
	w = request(t, f, "POST", "/state/archive/preview", string(payload))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var p archive.RestorePreview
	if e := json.Unmarshal(w.Body.Bytes(), &p); e != nil || !p.CanRestore {
		t.Fatal(p, e)
	}
	payload, _ = json.Marshal(map[string]any{"archive": a, "conflicts": "abort", "preview_token": p.PreviewToken, "confirm": true})
	w = request(t, f, "POST", "/state/archive/restore", string(payload))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	raw, e := settings.New(f.store).Get(context.Background(), "http-restored")
	if e != nil || string(raw) != "true" {
		t.Fatal(string(raw), e)
	}
}

type stalledBody struct {
	started, closed chan struct{}
	once            sync.Once
}

func (b *stalledBody) Read([]byte) (int, error) {
	b.once.Do(func() { close(b.started) })
	<-b.closed
	return 0, io.ErrClosedPipe
}
func (b *stalledBody) Close() error {
	select {
	case <-b.closed:
	default:
		close(b.closed)
	}
	return nil
}
func TestHTTPShutdownUnblocksAcceptedBodyAndLeavesBorrowedStoreAlive(t *testing.T) {
	f := setup(t)
	b := &stalledBody{started: make(chan struct{}), closed: make(chan struct{})}
	r := httptest.NewRequest("POST", "/api/v1/settings/import", b)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); f.h.ServeHTTP(w, r) }()
	select {
	case <-b.started:
	case <-time.After(time.Second):
		t.Fatal("body not admitted")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.h.Close() }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close did not join body")
	}
	<-done
	var n int
	if e := f.store.Reader.QueryRow("SELECT count(*) FROM settings").Scan(&n); e != nil {
		t.Fatal(e)
	}
	fresh := &stalledBody{started: make(chan struct{}), closed: make(chan struct{})}
	r = httptest.NewRequest("POST", "/api/v1/settings/import", fresh)
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
	select {
	case <-fresh.started:
		t.Fatal("closed rejection read body")
	case <-fresh.closed:
		t.Fatal("closed rejection closed body")
	default:
	}
}
