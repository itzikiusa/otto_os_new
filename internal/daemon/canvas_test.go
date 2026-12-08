package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/canvas"
	"otto/internal/events"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
)

type composedCanvasFixture struct {
	boot                         *bootFixture
	runtime                      *canvasRuntime
	handler                      http.Handler
	token, user, workspace, base string
}

func newComposedCanvasFixture(t *testing.T) *composedCanvasFixture {
	t.Helper()
	f := integrated(t, nil)
	user, token := seedAccount(t, f, "private-canvas-root", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "private canvas", t.TempDir(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := composeCanvas(context.Background(), f.store, auth.New(f.store), authRoutePolicy{store: f.store, grants: f.app.grants}, f.app.sessions, f.app.eventBus)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runtime.Close)
	fallback := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(418) })
	return &composedCanvasFixture{f, runtime, dispatchCanvas(fallback, runtime), token, user.ID, ws.ID, "/api/v1/workspaces/" + ws.ID + "/canvas/scenes"}
}
func (f *composedCanvasFixture) scene(t *testing.T) canvas.Scene {
	t.Helper()
	out := call(t, f.handler, "POST", f.base, `{"title":"private scene","doc":{"type":"excalidraw","elements":[]}}`, f.token, nil)
	status(t, out, 201)
	var scene canvas.Scene
	if err := json.Unmarshal(out.Body.Bytes(), &scene); err != nil || scene.ID == "" {
		t.Fatal(scene, err)
	}
	stored, err := f.runtime.repo.Get(context.Background(), scene.ID)
	if err != nil || stored == nil || stored.CreatedBy != f.user {
		t.Fatal(stored, err)
	}
	return scene
}
func TestDaemonCanvasConcreteRoundTripWorkspaceFeatureAndEvents(t *testing.T) {
	f := newComposedCanvasFixture(t)
	status(t, call(t, f.handler, "GET", "/api/v1/canvas/scenes", "", "", nil), 401)
	scene := f.scene(t)
	path := "/api/v1/canvas/scenes/" + scene.ID
	reader, token := seedAccount(t, f.boot, "private-canvas-reader", false)
	status(t, call(t, f.handler, "GET", path, "", token, nil), 403)
	if err := access.NewGrantsRepo(f.boot.store).SetGrants(context.Background(), reader.ID, []access.Grant{{Feature: access.Canvas, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	// Global feature permission cannot reveal another workspace's scene.
	status(t, call(t, f.handler, "GET", path, "", token, nil), 403)
	if _, err := f.boot.store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES(?,?,'viewer')`, f.workspace, reader.ID); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "GET", path, "", token, nil), 200)
	head := call(t, f.handler, "HEAD", path, "", token, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") == "0" {
		t.Fatal("source HEAD representation", head.Header())
	}
	status(t, call(t, f.handler, "PUT", path, `{"title":"denied"}`, token, nil), 403)
	// Feature Edit still does not confer workspace Editor.
	if err := access.NewGrantsRepo(f.boot.store).SetGrants(context.Background(), reader.ID, []access.Grant{{Feature: access.Canvas, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "PUT", path, `{"title":"denied"}`, token, nil), 403)
	row, err := sessionsrepo.New(f.boot.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.workspace, Kind: sessionmodel.Agent, Provider: "claude", Title: "private canvas refs", CWD: t.TempDir(), CreatedBy: f.user})
	if err != nil {
		t.Fatal(err)
	}
	sub := f.boot.app.eventBus.Subscribe()
	defer sub.Close()
	refs := "/api/v1/sessions/" + row.ID + "/canvas-refs"
	status(t, call(t, f.handler, "POST", refs, `{"scene_id":"`+scene.ID+`"}`, f.token, nil), 204)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for {
		event, err := sub.Recv(ctx)
		if err != nil {
			t.Fatal("actual CanvasRefsChanged missing", err)
		}
		if changed, ok := event.(events.CanvasRefsChanged); ok {
			if changed.WorkspaceID != f.workspace || changed.SessionID != row.ID {
				t.Fatal(changed)
			}
			break
		}
	}
	out := call(t, f.handler, "GET", refs, "", f.token, nil)
	status(t, out, 200)
	if !strings.Contains(out.Body.String(), scene.ID) {
		t.Fatal(out.Body.String())
	}
	status(t, call(t, f.handler, "DELETE", refs+"/"+scene.ID, "", f.token, nil), 204)
}
func TestDaemonCanvasSourceRouteShapesAndCredentialGuards(t *testing.T) {
	f := newComposedCanvasFixture(t)
	scene := f.scene(t)
	paths := []struct{ path, allow string }{
		{"/api/v1/canvas/scenes", "GET,HEAD"}, {f.base, "GET,HEAD,POST"},
		{"/api/v1/canvas/scenes/" + scene.ID, "GET,HEAD,PUT,DELETE"},
		{"/api/v1/canvas/scenes/x/versions", "GET,HEAD"},
		{"/api/v1/canvas/scenes/x/versions/v/restore", "POST"},
		{"/api/v1/canvas/files/" + strings.Repeat("a", 64), "GET,HEAD"},
		{"/api/v1/sessions/s/canvas-refs", "GET,HEAD,POST"},
		{"/api/v1/sessions/s/canvas-refs/x", "DELETE"},
	}
	for _, v := range paths {
		out := call(t, f.handler, "PATCH", v.path, "", f.token, nil)
		status(t, out, 405)
		if out.Header().Get("Allow") != v.allow {
			t.Fatal(v.path, out.Header())
		}
	}
	for _, path := range []string{"/api/v1/canvas/scenes/", "/api/v1/canvas/scenes/x/assist", "/api/v1/canvas/assist", "/api/v1/canvas/scenes/x/extra"} {
		status(t, call(t, f.handler, "POST", path, `{}`, f.token, nil), 418)
	}
	row, err := sessionsrepo.New(f.boot.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.workspace, Kind: sessionmodel.Agent, Provider: "claude", Title: "private read-only canvas", CWD: t.TempDir(), CreatedBy: f.user, Meta: json.RawMessage(`{"read_only":true}`)})
	if err != nil {
		t.Fatal(err)
	}
	tokens := auth.New(f.boot.store)
	managed, _, err := tokens.IssueSessionAPIToken(context.Background(), f.user, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/canvas/scenes", "", managed, nil), 200)
	out := call(t, f.handler, "POST", f.base, `{}`, managed, nil)
	status(t, out, 403)
	if !strings.Contains(out.Body.String(), "this agent session is read-only") {
		t.Fatal(out.Body.String())
	}
	mcp, err := tokens.IssueMCPToken(context.Background(), f.user, nil)
	if err != nil {
		t.Fatal(err)
	}
	share, _, err := tokens.IssueShareToken(context.Background(), f.user, row.ID, auth.Viewer, 60, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{mcp, share} {
		status(t, call(t, f.handler, "GET", "/api/v1/canvas/scenes", "", token, nil), 403)
	}
}

type canvasStalledBody struct {
	entered, closed, closing, release chan struct{}
	readOnce, closeOnce               sync.Once
}

func newCanvasStalledBody() *canvasStalledBody {
	return &canvasStalledBody{entered: make(chan struct{}), closed: make(chan struct{}), closing: make(chan struct{}), release: make(chan struct{})}
}
func (b *canvasStalledBody) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.entered) })
	<-b.closed
	return 0, io.ErrClosedPipe
}
func (b *canvasStalledBody) Close() error {
	b.closeOnce.Do(func() { close(b.closing); close(b.closed) })
	<-b.release
	return nil
}

type canvasDeadlineWriter struct {
	*httptest.ResponseRecorder
	deadline atomic.Bool
}

func (w *canvasDeadlineWriter) SetReadDeadline(time.Time) error { w.deadline.Store(true); return nil }

type canvasUnwrapWriter struct{ http.ResponseWriter }

func (w canvasUnwrapWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func canvasStalledRequest(path, token string, b *canvasStalledBody) *http.Request {
	r := httptest.NewRequest("POST", path, nil)
	r.Body = b
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}
func canvasBodyUntouched(t *testing.T, b *canvasStalledBody) {
	t.Helper()
	select {
	case <-b.entered:
		t.Error("rejected body read")
	default:
	}
	select {
	case <-b.closing:
		t.Error("rejected body closed")
	default:
	}
}
func TestDaemonCanvasCloseInterruptsBodyAndJoinsCancellationCallback(t *testing.T) {
	f := newComposedCanvasFixture(t)
	denied := newCanvasStalledBody()
	defer close(denied.release)
	out := httptest.NewRecorder()
	f.handler.ServeHTTP(out, canvasStalledRequest(f.base, "", denied))
	status(t, out, 401)
	canvasBodyUntouched(t, denied)
	body := newCanvasStalledBody()
	defer func() {
		select {
		case <-body.release:
		default:
			close(body.release)
		}
		_ = body.Close()
	}()
	writer := &canvasDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	handled := make(chan struct{})
	go func() {
		defer close(handled)
		f.handler.ServeHTTP(canvasUnwrapWriter{writer}, canvasStalledRequest(f.base, f.token, body))
	}()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("authenticated extraction never entered body")
	}
	closed := make(chan struct{})
	go func() { f.runtime.Close(); close(closed) }()
	select {
	case <-body.closing:
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not interrupt accepted body")
	}
	if !writer.deadline.Load() {
		t.Error("ResponseController lost original writer read deadline")
	}
	select {
	case <-closed:
		t.Error("Close returned before body cancellation callback joined")
	default:
	}
	close(body.release)
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not join callback/handler")
	}
	// Runtime has joined its lease/callback; this external observer closes
	// only after ServeHTTP returns. Let that caller continuation be scheduled.
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("handler survived runtime Close")
	}
	if err := f.boot.store.Reader.PingContext(context.Background()); err != nil {
		t.Fatal("borrowed store closed", err)
	}
	late := newCanvasStalledBody()
	defer close(late.release)
	out = httptest.NewRecorder()
	f.handler.ServeHTTP(out, canvasStalledRequest(f.base, f.token, late))
	status(t, out, 503)
	canvasBodyUntouched(t, late)
	f.runtime.Close()
}
func TestDaemonCanvasRejectsMissingActualDependencies(t *testing.T) {
	f := newComposedCanvasFixture(t)
	p := authRoutePolicy{store: f.boot.store, grants: f.boot.app.grants}
	if _, err := composeCanvas(nil, f.boot.store, auth.New(f.boot.store), p, f.boot.app.sessions, f.boot.app.eventBus); err == nil {
		t.Error("nil lifetime accepted")
	}
	if _, err := composeCanvas(context.Background(), nil, auth.New(f.boot.store), p, f.boot.app.sessions, f.boot.app.eventBus); err == nil {
		t.Error("nil store accepted")
	}
	if _, err := composeCanvas(context.Background(), f.boot.store, nil, p, f.boot.app.sessions, f.boot.app.eventBus); err == nil {
		t.Error("nil authentication accepted")
	}
	if _, err := composeCanvas(context.Background(), f.boot.store, auth.New(f.boot.store), p, nil, f.boot.app.eventBus); err == nil {
		t.Error("nil manager accepted")
	}
	if _, err := composeCanvas(context.Background(), f.boot.store, auth.New(f.boot.store), p, f.boot.app.sessions, nil); err == nil {
		t.Error("nil events accepted")
	}
}

func TestDaemonCanvasCloseCancelsRealAuthenticationBeforeDAO(t *testing.T) {
	f := newComposedCanvasFixture(t)
	// Occupy the real SQL reader instead of replacing authentication with a hook.
	f.boot.store.Reader.SetMaxOpenConns(1)
	conn, err := f.boot.store.Reader.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	before := f.boot.store.Reader.Stats().WaitCount
	handled := make(chan struct{})
	go func() { defer close(handled); call(t, f.handler, "GET", "/api/v1/canvas/scenes", "", f.token, nil) }()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for f.boot.store.Reader.Stats().WaitCount == before {
		select {
		case <-deadline.C:
			t.Fatal("authentication did not wait on actual reader pool")
		case <-tick.C:
		}
	}
	closed := make(chan struct{})
	go func() { f.runtime.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		_ = conn.Close()
		t.Fatal("Close failed to cancel and join accepted authentication")
	}
	select {
	case <-handled:
	default:
		t.Fatal("authentication handler survived Close")
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.boot.store.Reader.PingContext(context.Background()); err != nil {
		t.Fatal("Canvas closed borrowed store", err)
	}
	sub := f.boot.app.eventBus.Subscribe()
	defer sub.Close()
	if _, err := f.boot.app.eventBus.Publish(events.CanvasRefsChanged{WorkspaceID: f.workspace, SessionID: "borrowed-lifetime"}); err != nil {
		t.Fatal("Canvas closed borrowed bus", err)
	}
	if _, err := sub.TryRecv(); err != nil {
		t.Fatal("borrowed bus no longer delivers", err)
	}
}
