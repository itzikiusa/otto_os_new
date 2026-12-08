package daemon

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/meta"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
)

func composedCanvasAssistOptions(t *testing.T, f *composedCanvasFixture) canvasBootOptions {
	t.Helper()
	home, ok := f.boot.options.Home()
	if !ok {
		t.Fatal("private owned HOME missing")
	}
	return canvasBootOptions{Home: home, Providers: meta.NewRegistry(nil, f.boot.options.ProviderHost), Assistant: f.boot.app.database.assistant}
}
func composeCanvasAssistFixture(t *testing.T) (*composedCanvasFixture, canvasBootOptions) {
	t.Helper()
	f := newComposedCanvasFixture(t)
	o := composedCanvasAssistOptions(t, f)
	r, e := composeCanvas(context.Background(), f.boot.store, auth.New(f.boot.store), authRoutePolicy{store: f.boot.store, grants: f.boot.app.grants}, f.boot.app.sessions, f.boot.app.eventBus, o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(r.Close)
	f.runtime = r
	f.handler = dispatchCanvas(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)
	return f, o
}
func TestCanvasAssistCompositionBorrowsActualSharedTurnsAndExposesOnlyRealRoutes(t *testing.T) {
	f, o := composeCanvasAssistFixture(t)
	scene := f.scene(t)
	if f.runtime.assist == nil || o.Assistant.turns == nil {
		t.Fatal("actual assist missing")
	}
	p := "/api/v1/canvas/scenes/" + scene.ID + "/assist"
	for _, path := range []string{p, p + "/stop", "/api/v1/canvas/assist/preview"} {
		w := call(t, f.handler, "PATCH", path, "", f.token, nil)
		status(t, w, 405)
		if w.Header().Get("Allow") != "POST" {
			t.Fatal(w.Header())
		}
	}
	// Real standard JSON and real role/repository service paths, without any
	// provider launch in these bounded helper tests.
	status(t, call(t, f.handler, "POST", p, `{"prompt":1}`, f.token, nil), 422)
	w := call(t, f.handler, "POST", p+"/stop", "not JSON", f.token, nil)
	status(t, w, 200)
	if w.Body.String() != `{"stopping":false}` {
		t.Fatal(w.Body.String())
	}
	status(t, call(t, f.handler, "POST", "/api/v1/canvas/assist/preview", `{"prompt":"private"}`, f.token, nil), 400)
	status(t, call(t, f.handler, "POST", p+"/stop/", "", f.token, nil), 418)
	f.runtime.Close()
	status(t, call(t, f.handler, "POST", p+"/stop", "", f.token, nil), 503)
	// Close must not close the borrowed shared runner. A real owned-turn call
	// reaches its persisted resume owner gate, refusing before any PTY/CLI.
	foreign, _ := seedAccount(t, f.boot, "private-canvas-foreign-owner", false)
	row, e := sessionsrepo.New(f.boot.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.workspace, Kind: sessionmodel.Agent, Provider: "not-an-executable", Title: "private foreign resume", CWD: t.TempDir(), CreatedBy: foreign.ID})
	if e != nil {
		t.Fatal(e)
	}
	user, e := auth.New(f.boot.store).Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	_, e = o.Assistant.turns.RunOwnedAgentTurn(context.Background(), agentrun.AgentTurn{Workspace: workspaces.Workspace{ID: f.workspace}, User: user.EffectiveUser, Request: agentrun.TurnRequest{ExistingSessionID: &row.ID, Provider: "not-an-executable"}})
	var domain core.Error
	if !errors.As(e, &domain) || domain.Kind != core.Forbidden {
		t.Fatal("Canvas closed/replaced borrowed turn service", e)
	}
	if e = f.boot.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("Canvas closed borrowed store", e)
	}
}
func TestCanvasAssistCompositionRejectsMissingCapturedDependenciesAndMarker(t *testing.T) {
	f := newComposedCanvasFixture(t)
	original := composedCanvasAssistOptions(t, f)
	compose := func(o ...canvasBootOptions) (*canvasRuntime, error) {
		return composeCanvas(context.Background(), f.boot.store, auth.New(f.boot.store), authRoutePolicy{store: f.boot.store, grants: f.boot.app.grants}, f.boot.app.sessions, f.boot.app.eventBus, o...)
	}
	for i := 0; i < 5; i++ {
		o := original
		switch i {
		case 0:
			o.Home = ""
		case 1:
			o.Home = "relative-home"
		case 2:
			o.Providers = nil
		case 3:
			o.Assistant = nil
		case 4:
			o.Assistant = &databaseAssistantRuntime{}
		}
		if r, e := compose(o); r != nil || e == nil {
			if r != nil {
				r.Close()
			}
			t.Fatal(i, r, e)
		}
	}
	if r, e := compose(original, original); r != nil || e == nil {
		if r != nil {
			r.Close()
		}
		t.Fatal("ambiguous configuration accepted", r, e)
	}
	dir, e := ownedStateDirectory(context.Background(), f.boot.store)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private validation marker"), 0600); e != nil {
		t.Fatal(e)
	}
	if r, e := compose(original); r != nil || e == nil || !strings.Contains(e.Error(), "validation-only") {
		if r != nil {
			r.Close()
		}
		t.Fatal("validation profile activated Canvas assist", r, e)
	}
	if _, e = os.Stat(filepath.Join(dir, "canvas")); !os.IsNotExist(e) {
		t.Fatal("marker refusal created scratch", e)
	}
}

func TestCanvasAssistCompositionCloseUnblocksAndJoinsStandardJSONExtraction(t *testing.T) {
	f, _ := composeCanvasAssistFixture(t)
	scene := f.scene(t)
	body := newCanvasStalledBody()
	defer func() {
		select {
		case <-body.release:
		default:
			close(body.release)
		}
		_ = body.Close()
	}()
	r := canvasStalledRequest("/api/v1/canvas/scenes/"+scene.ID+"/assist", f.token, body)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); f.handler.ServeHTTP(w, r) }()
	canvasAssistWait(t, body.entered, "body extraction")
	closed := make(chan struct{})
	go func() { f.runtime.Close(); close(closed) }()
	canvasAssistWait(t, body.closing, "body cancellation")
	select {
	case <-closed:
		t.Fatal("Close returned before accepted extraction/callback joined")
	default:
	}
	close(body.release)
	canvasAssistWait(t, closed, "runtime Close")
	canvasAssistWait(t, done, "handler join")
	if e := f.boot.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal(e)
	}
}
func canvasAssistWait(t *testing.T, ch <-chan struct{}, stage string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("private Canvas assist fixture timed out waiting for " + stage)
	}
}
