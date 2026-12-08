package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/hostguard"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestDaemonSessionRoomsUsesActualBorrowedDependenciesAndSourceRoutes(t *testing.T) {
	secret := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secret })
	_, token := seedAccount(t, f, "private-session-room-owner", true)
	tokens := auth.WithCache(f.store, f.app.cache)
	options := f.options.HostOptions
	options.Settings = decodedSettings{repo: settings.New(f.store)}
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	runtime, e := composeSessionRooms(parent, f.store, tokens, authRoutePolicy{store: f.store, grants: f.app.grants}, hostguard.New(options), f.app.sessions, secret, f.options.apiOrigin, "", nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := runtime.Close(context.Background()); e != nil {
			t.Error(e)
		}
	})
	if runtime.service.Manager() != f.app.sessions {
		t.Fatal("borrowed actual manager replaced")
	}
	handler := dispatchSessionRooms(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(418) }), runtime)
	status(t, call(t, handler, "GET", "/api/v1/rooms", "", token, nil), 200)
	status(t, call(t, handler, "GET", "/api/v1/rooms", "", "", nil), 401)
	status(t, call(t, handler, "POST", "/api/v1/room-join", "{", "", nil), 400)
	status(t, call(t, handler, "POST", "/api/v1/sessions/%FF/room", `{"name":"Host"}`, token, nil), 400)
	status(t, call(t, handler, "GET", "/api/v1/rooms-extra", "", token, nil), 418)
	status(t, call(t, handler, "GET", "/ws/rooms/x/terminal/extra", "", token, nil), 418)
	status(t, call(t, handler, "PUT", "/api/v1/room-settings", `{"public_origin":"https://rooms.example.test","stun_urls":[],"turn_urls":[],"relay_only":false,"turn_secret":"private-owned-fixture"}`, token, nil), 200)
	got, e := runtime.service.ICE().Settings(context.Background())
	if e != nil || !got.TURNSecretConfigured {
		t.Fatal("concrete shared secret store not used", e)
	}

	viewer, viewerToken := seedAccount(t, f, "private-session-room-viewer", false)
	if e = f.app.grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, handler, "GET", "/api/v1/rooms", "", viewerToken, nil), 200)
	status(t, call(t, handler, "HEAD", "/api/v1/rooms", "", viewerToken, nil), 403)
	workspace, e := workspaces.New(f.store).Create(context.Background(), "Private room policy", t.TempDir(), viewer.ID)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: workspace.ID, CreatedBy: viewer.ID, Kind: sessionmodel.Agent, Provider: "shell", Title: "Private room policy", CWD: workspace.RootPath, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := tokens.IssueSessionAPIToken(context.Background(), viewer.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	// The concrete shared managed-write guard must run before JSON extraction.
	status(t, call(t, handler, "POST", "/api/v1/sessions/"+row.ID+"/room", "{", managed, nil), 403)

	body := &sessionRoomsHeldBody{read: make(chan struct{}), closing: make(chan struct{}), release: make(chan struct{})}
	pending := httptest.NewRequest("POST", "http://localhost/api/v1/room-join", body)
	pending.RemoteAddr = "127.0.0.1:32123"
	pending.Header.Set("Content-Type", "application/json")
	requestDone := make(chan struct{})
	go func() { defer close(requestDone); handler.ServeHTTP(httptest.NewRecorder(), pending) }()
	var release sync.Once
	defer func() { release.Do(func() { close(body.release) }); <-requestDone }()
	select {
	case <-body.read:
	case <-time.After(time.Second):
		t.Fatal("body not admitted")
	}
	cancel()
	deadline, stop := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer stop()
	if e = runtime.Close(deadline); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatalf("unfinished runtime owner lost: %v", e)
	}
	select {
	case <-body.closing:
	default:
		t.Fatal("parent cancellation did not close owned body")
	}
	retry := make(chan error, 1)
	go func() { retry <- runtime.Close(context.Background()) }()
	select {
	case e = <-retry:
		t.Fatalf("retry abandoned unfinished cleanup: %v", e)
	case <-time.After(30 * time.Millisecond):
	}
	release.Do(func() { close(body.release) })
	select {
	case e = <-retry:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("runtime failed to join released body")
	}
	select {
	case <-requestDone:
	default:
		t.Fatal("runtime close returned before admitted handler")
	}
	if e = runtime.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, handler, "GET", "/api/v1/rooms", "", token, nil), 409)
	if e = settings.New(f.store).Put(context.Background(), "private_after_room_close", []byte(`true`)); e != nil {
		t.Fatal("borrowed store closed", e)
	}
}

func TestDaemonSessionRoomsOCRPathIsExplicitAndOptional(t *testing.T) {
	if e := validateRoomOCRExecutable(""); e != nil {
		t.Fatal("missing OCR disabled unrelated rooms", e)
	}
	if e := validateRoomOCRExecutable("ottod"); e == nil {
		t.Fatal("ambient PATH accepted")
	}
	dir := t.TempDir()
	if e := validateRoomOCRExecutable(dir); e == nil {
		t.Fatal("directory accepted as OCR helper")
	}
	path := filepath.Join(dir, "ottod")
	if e := os.WriteFile(path, []byte("private fixture path; never executed"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := validateRoomOCRExecutable(path); e == nil {
		t.Fatal("nonexecutable helper accepted")
	}
	if e := os.Chmod(path, 0700); e != nil {
		t.Fatal(e)
	}
	if e := validateRoomOCRExecutable(path); e != nil {
		t.Fatal(e)
	}
}

// A controlled reader exercises actual host/leaf shutdown ownership without a
// child process or assumptions that every ResponseWriter implements deadlines.
type sessionRoomsHeldBody struct {
	read, closing, release chan struct{}
	readOnce, closeOnce    sync.Once
}

func (b *sessionRoomsHeldBody) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.read) })
	<-b.closing
	return 0, io.EOF
}
func (b *sessionRoomsHeldBody) Close() error {
	b.closeOnce.Do(func() { close(b.closing) })
	<-b.release
	return nil
}
