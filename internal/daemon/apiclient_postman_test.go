package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/apiclient/postmansync"
	"otto/internal/auth"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Actual application dispatch/auth/settings/store, with no API key: every path
// ends before the fixed external origin. No provider/process or remote request.
func TestIntegratedPostmanSyncActualMountAndSourceAdmission(t *testing.T) {
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = vault })
	owner, token := seedAccount(t, f, "postman-mounted-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Postman private", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/" + ws.ID + "/api-client/postman/sync"
	status(t, call(t, f.app.handler, "POST", path, "{", "", nil), 401)
	w := call(t, f.app.handler, "POST", path, `{}`, token, nil)
	status(t, w, 400)
	if !strings.Contains(w.Body.String(), "no Postman API key") {
		t.Fatal("real mounted sync not selected", w.Body.String())
	}
	viewer, viewToken := seedAccount(t, f, "postman-mounted-viewer", false)
	if e = f.app.grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", path, "{", viewToken, nil), 403)
	if e = f.app.grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	if e = workspaces.New(f.store).SetMember(context.Background(), ws.ID, viewer.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", path, "{", viewToken, nil), 400)
	status(t, call(t, f.app.handler, "POST", path, `{}`, viewToken, nil), 403)
	session, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "Private policy", CWD: ws.RootPath, CreatedBy: owner.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := auth.New(f.store).IssueSessionAPIToken(context.Background(), owner.ID, session.ID)
	if e != nil {
		t.Fatal(e)
	}
	w = call(t, f.app.handler, "POST", path, "{", managed, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "read-only") {
		t.Fatal("managed policy not before JSON", w.Body.String())
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/%FF/api-client/postman/sync", `{}`, token, nil), 400)
	for _, method := range []string{"GET", "HEAD"} {
		w = call(t, f.app.handler, method, path, "", token, nil)
		if w.Code != 405 || w.Header().Get("Allow") != "POST" {
			t.Fatal("method contract", method, w.Code, w.Body.String())
		}
	}
	// Source lib.rs wraps routing in tower-http0.7.1 CorsLayer. Its OPTIONS
	// branch constructs Response::new(default body), hence exact200 before auth
	// or leaf405, even without Origin. Do not conflate the two method surfaces.
	w = call(t, f.app.handler, "OPTIONS", path, "", "", nil)
	status(t, w, 200)
	if w.Header().Get("Access-Control-Allow-Methods") != "GET,POST,PUT,PATCH,DELETE,OPTIONS" || w.Header().Get("Access-Control-Allow-Headers") == "" {
		t.Fatal("source outer CORS not retained", w.Header())
	}
	// Corrupt remembered map remains the source's empty-map fallback, and sync
	// never populates the repository's imported document tables.
	if e = vault.Put(postmansync.SecretRef, `{"api_key":3}`); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", path, `{}`, token, nil), 400)
	// A stored invalid header is rejected before any socket is opened. This
	// proves that the actual mounted service reads the exact supplied SecretStore
	// without using an external Postman request or exposing a credential.
	if e = vault.Put(postmansync.SecretRef, `{"api_key":"\n"}`); e != nil {
		t.Fatal(e)
	}
	w = call(t, f.app.handler, "POST", path, `{}`, token, nil)
	status(t, w, 502)
	if !strings.Contains(w.Body.String(), "builder error") {
		t.Fatal("mounted remembered key not resolved", w.Body.String())
	}
	var n int
	if e = f.store.Reader.QueryRow("SELECT COUNT(*) FROM api_collections").Scan(&n); e != nil || n != 0 {
		t.Fatal(n, e)
	}
}

func TestAPIClientPostmanCloseJoinsOriginalBodyAndPreservesBorrowers(t *testing.T) {
	f := newAPIClientHostFixture(t)
	r := f.compose(t, context.Background())
	deadline := new(atomic.Bool)
	body := &notificationHostJoinBody{notificationHostBody: newNotificationHostBody(), started: make(chan struct{}), mayReturn: make(chan struct{}), deadline: deadline}
	var once sync.Once
	release := func() { once.Do(func() { close(body.mayReturn) }) }
	defer release()
	defer body.notificationHostBody.Close()
	req := f.request("POST", f.path("postman/sync"), "")
	req.Header.Set("Content-Type", "application/json")
	req.Body = body
	writer := &notificationHostWriter{ResponseRecorder: httptest.NewRecorder(), deadline: deadline, wrote: make(chan struct{})}
	handled := make(chan struct{})
	go func() { defer close(handled); dispatchAPIClient(http.NotFoundHandler(), r).ServeHTTP(writer, req) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("actual Postman JSON body not admitted")
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case <-body.started:
	case <-time.After(3 * time.Second):
		t.Fatal("original body not interrupted")
	}
	if body.beforeDeadline.Load() {
		t.Fatal("body Close preceded transport deadline")
	}
	select {
	case <-closed:
		t.Fatal("owner returned before original body Close callback joined")
	case <-time.After(25 * time.Millisecond):
	}
	release()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("owner did not join")
	}
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("handler not joined")
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed store closed", e)
	}
	if e := f.secret.Put("after-postman-close", "private"); e != nil {
		t.Fatal("borrowed secrets closed", e)
	}
	untouched := newNotificationHostBody()
	defer untouched.Close()
	req = f.request("POST", f.path("postman/sync"), "")
	req.Body = untouched
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
	untouchedNotificationHostBody(t, untouched)
}

func TestAPIClientPostmanBorrowsExactRepositoryAndRetiresService(t *testing.T) {
	f := newAPIClientHostFixture(t)
	r := f.compose(t, context.Background())
	if r.postman == nil || r.postmanHTTP == nil || !r.postman.UsesRepository(r.repo) || !r.postman.UsesStore(f.store) {
		t.Fatal("Postman did not borrow actual API-client owners")
	}
	actor, e := f.tokens.Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	if e = r.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e = r.postman.Sync(context.Background(), f.workspace, actor.EffectiveUser, postmansync.Request{}); e == nil || !strings.Contains(e.Error(), "closed") {
		t.Fatal("borrowed direct service remained admitted", e)
	}
	if e = f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal(e)
	}
}
