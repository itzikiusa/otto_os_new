package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/processidentity"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/telemetry"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type telemetryHostFixture struct {
	boot    *bootFixture
	runtime *telemetryRuntime
	handler http.Handler
	token   string
}

func newTelemetryHostFixture(t *testing.T) *telemetryHostFixture {
	t.Helper()
	f := integrated(t, nil)
	_, token := seedAccount(t, f, "telemetry-host-root", true)
	inspector, err := processidentity.NewInspector()
	if err != nil {
		t.Fatal(err)
	}
	home, ok := f.options.Home()
	if !ok {
		t.Fatal("missing private home")
	}
	runtime, err := composeTelemetry(context.Background(), f.store, auth.WithCache(f.store, f.app.cache), authRoutePolicy{store: f.store, grants: f.app.grants}, f.app.usage, f.app.sessions, f.app.eventBus, telemetryHostOptions{Inspector: inspector, Headless: true, Home: home})
	if err != nil {
		if runtime != nil {
			runtime.Close(context.Background())
		}
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := runtime.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if runtime.usage != f.app.usage || runtime.manager != f.app.sessions || runtime.bus != f.app.eventBus || runtime.inspector != inspector {
		t.Fatal("host borrowed replacements")
	}
	return &telemetryHostFixture{f, runtime, dispatchTelemetry(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(418) }), runtime), token}
}
func TestTelemetryHostActualBorrowedDependenciesAndRootPolicy(t *testing.T) {
	f := newTelemetryHostFixture(t)
	status(t, call(t, f.handler, "GET", "/api/v1/telemetry/config", "", "", nil), 401)
	status(t, call(t, f.handler, "GET", "/api/v1/telemetry/config", "", f.token, nil), 200)
	_, nonroot := seedAccount(t, f.boot, "telemetry-host-nonroot", false)
	w := call(t, f.handler, "PUT", "/api/v1/telemetry/config", "{", nonroot, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "requires usage:admin") {
		t.Fatal("feature before JSON/root order", w.Body.String())
	}
	cfg := telemetry.DefaultConfig()
	cfg.TracesDays = 2
	raw, _ := json.Marshal(cfg)
	status(t, call(t, f.handler, "PUT", "/api/v1/telemetry/config", string(raw), f.token, nil), 200)
	persisted, err := settings.New(f.boot.store).Get(context.Background(), "application_telemetry")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := telemetry.DecodeConfig(persisted)
	if err != nil || stored != f.runtime.service.Config() {
		t.Fatal(string(persisted), err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/telemetry/config/", "", f.token, nil), 418)
	if f.runtime.service.Status().CollectorReady || f.runtime.service.Status().Enabled {
		t.Fatal("headless disabled host fabricated readiness")
	}
}
func TestTelemetryHostRejectsMissingFactsBeforeStartup(t *testing.T) {
	f := integrated(t, nil)
	_, token := seedAccount(t, f, "telemetry-invalid-root", true)
	_ = token
	inspector, err := processidentity.NewInspector()
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range []telemetryHostOptions{{Headless: true, Home: t.TempDir()}, {Inspector: inspector, Home: t.TempDir()}, {Inspector: inspector, Headless: true}} {
		owner, e := composeTelemetry(context.Background(), f.store, auth.WithCache(f.store, f.app.cache), authRoutePolicy{store: f.store, grants: f.app.grants}, f.app.usage, f.app.sessions, f.app.eventBus, o)
		if e == nil || owner != nil {
			if owner != nil {
				owner.Close(context.Background())
			}
			t.Fatal("incomplete host facts accepted", e)
		}
	}
}
func TestTelemetryHostCloseCancelsAndJoinsOriginalBodyBeforeService(t *testing.T) {
	f := newTelemetryHostFixture(t)
	deadline := &atomic.Bool{}
	body := &notificationHostJoinBody{notificationHostBody: newNotificationHostBody(), started: make(chan struct{}), mayReturn: make(chan struct{}), deadline: deadline}
	var once sync.Once
	release := func() { once.Do(func() { close(body.mayReturn) }) }
	defer release()
	req := httptest.NewRequest("PUT", "/api/v1/telemetry/config", body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+f.token)
	writer := &notificationHostWriter{ResponseRecorder: httptest.NewRecorder(), deadline: deadline, wrote: make(chan struct{})}
	handled := make(chan struct{})
	go func() { defer close(handled); f.runtime.ServeHTTP(writer, req) }()
	select {
	case <-body.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("body not admitted")
	}
	short, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := f.runtime.Close(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("unjoined Close pretended complete", err)
	}
	if f.runtime.ShutdownComplete() {
		t.Fatal("retained original body not joined")
	}
	select {
	case <-body.started:
	case <-time.After(time.Second):
		t.Fatal("original body not closed")
	}
	status(t, call(t, f.handler, "GET", "/api/v1/telemetry/config", "", f.token, nil), 503)
	release()
	select {
	case <-handled:
	case <-time.After(2 * time.Second):
		t.Fatal("handler not joined")
	}
	if err := f.runtime.Close(context.Background()); err != nil || !f.runtime.ShutdownComplete() {
		t.Fatal("retry did not join owned service", err)
	}
	if _, err := f.boot.store.Reader.ExecContext(context.Background(), "SELECT 1"); err != nil {
		t.Fatal("borrowed store closed", err)
	}
}
func TestTelemetryHostDefaultsInvalidPersistedConfig(t *testing.T) {
	f := integrated(t, func(store *state.Store, _ *BootOptions) {
		if err := settings.New(store).Put(context.Background(), "application_telemetry", json.RawMessage(`{"traces_days":0}`)); err != nil {
			t.Fatal(err)
		}
	})
	inspector, err := processidentity.NewInspector()
	if err != nil {
		t.Fatal(err)
	}
	home, _ := f.options.Home()
	r, err := composeTelemetry(context.Background(), f.store, auth.WithCache(f.store, f.app.cache), authRoutePolicy{store: f.store, grants: f.app.grants}, f.app.usage, f.app.sessions, f.app.eventBus, telemetryHostOptions{Inspector: inspector, Headless: true, Home: home})
	if err != nil {
		if r != nil {
			r.Close(context.Background())
		}
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	if r.service.Config() != telemetry.DefaultConfig() {
		t.Fatal("invalid persisted config did not default", r.service.Config())
	}
}

func TestTelemetryHostActualManagedRootAuthorityAndReadOnlyOrder(t *testing.T) {
	f := newTelemetryHostFixture(t)
	repo := auth.WithCache(f.boot.store, f.boot.app.cache)
	actor, err := repo.Authenticate(context.Background(), f.token)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.boot.store).Create(context.Background(), "Private telemetry policy", t.TempDir(), actor.EffectiveUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	row, err := sessionsrepo.New(f.boot.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "private-unlaunched", Title: "Telemetry policy", CWD: t.TempDir(), CreatedBy: actor.EffectiveUser.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := repo.IssueSessionAPIToken(context.Background(), actor.EffectiveUser.ID, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/telemetry/status", "", token, nil), 200)
	denied := call(t, f.handler, "POST", "/api/v1/telemetry/analyze", "", token, nil)
	status(t, denied, 403)
	if !strings.Contains(denied.Body.String(), "read-only") {
		t.Fatal(denied.Body.String())
	}
	if _, err = f.boot.store.Writer.Exec(`UPDATE sessions SET meta_json='{}' WHERE id=?`, row.ID); err != nil {
		t.Fatal(err)
	}
	denied = call(t, f.handler, "POST", "/api/v1/telemetry/profile", "", token, nil)
	status(t, denied, 403)
	if !strings.Contains(denied.Body.String(), "cannot use root authority") {
		t.Fatal(denied.Body.String())
	}
	denied = call(t, f.handler, "PUT", "/api/v1/telemetry/config", "{", token, nil)
	status(t, denied, 403)
	if !strings.Contains(denied.Body.String(), "cannot administer Otto") {
		t.Fatal("config credential class must precede JSON", denied.Body.String())
	}
}
func TestTelemetryHostValidationMarkerAndReadFailurePrecedeService(t *testing.T) {
	f := integrated(t, nil)
	inspector, err := processidentity.NewInspector()
	if err != nil {
		t.Fatal(err)
	}
	home, _ := f.options.Home()
	dir, err := ownedStateDirectory(context.Background(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	compose := func() (*telemetryRuntime, error) {
		return composeTelemetry(context.Background(), f.store, auth.WithCache(f.store, f.app.cache), authRoutePolicy{store: f.store, grants: f.app.grants}, f.app.usage, f.app.sessions, f.app.eventBus, telemetryHostOptions{Inspector: inspector, Headless: true, Home: home})
	}
	marker := filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY")
	if err = os.WriteFile(marker, []byte("private fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if owner, e := compose(); e == nil || owner != nil {
		t.Fatal("validation-only profile activated", e)
	}
	if err = os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`INSERT INTO settings(key,value_json) VALUES('application_telemetry','{') ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json`); err != nil {
		t.Fatal(err)
	}
	if owner, e := compose(); e == nil || owner != nil || !strings.Contains(e.Error(), "read telemetry setting") {
		t.Fatal("failed settings read fabricated a default owner", e)
	}
}
