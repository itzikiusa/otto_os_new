package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/netguard"
	"otto/internal/secrets"
	"otto/internal/workspaces"
)

type apiClientHostFixture struct {
	*notificationHostFixture
	policy    authRoutePolicy
	secret    *secrets.FileStore
	guard     *netguard.Guard
	workspace string
}

func newAPIClientHostFixture(t *testing.T) *apiClientHostFixture {
	t.Helper()
	f := &apiClientHostFixture{notificationHostFixture: newNotificationHostFixture(t), guard: &netguard.Guard{}, secret: secrets.NewFileStore(t.TempDir())}
	f.policy = authRoutePolicy{store: f.store, grants: access.NewGrantsRepo(f.store)}
	a, e := f.tokens.Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	w, e := workspaces.New(f.store).Create(context.Background(), "Private API", t.TempDir(), a.EffectiveUser.ID)
	if e != nil {
		t.Fatal(e)
	}
	f.workspace = w.ID
	return f
}
func (f *apiClientHostFixture) compose(t *testing.T, parent context.Context) *apiClientRuntime {
	t.Helper()
	r, e := composeAPIClient(parent, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { r.Close() })
	return r
}
func (f *apiClientHostFixture) path(tail string) string {
	return "/api/v1/workspaces/" + f.workspace + "/api-client/" + tail
}
func (f *apiClientHostFixture) call(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, f.request(method, path, body))
	return w
}
func (f *apiClientHostFixture) allowLocal(t *testing.T) {
	t.Helper()
	if _, e := f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, f.workspace); e != nil {
		t.Fatal(e)
	}
}
func TestAPIClientHostActualRESTAndSingleBorrowableExecutor(t *testing.T) {
	f := newAPIClientHostFixture(t)
	r := f.compose(t, context.Background())
	var sends atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		sends.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, "private API fixture")
	}))
	defer peer.Close()
	h := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)
	w := f.call(h, "POST", f.path("collections"), `{"name":"Private"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var collection apiclient.Collection
	if e := json.Unmarshal(w.Body.Bytes(), &collection); e != nil {
		t.Fatal(e)
	}
	if rows, e := r.repo.ListCollections(context.Background(), f.workspace); e != nil || len(rows) != 1 || rows[0].ID != collection.ID {
		t.Fatal(rows, e)
	}
	body, _ := json.Marshal(map[string]any{"method": "GET", "url": peer.URL})
	w = f.call(h, "POST", f.path("execute"), string(body))
	if w.Code != 502 || sends.Load() != 0 {
		t.Fatal("local access default weakened", w.Code, w.Body.String(), sends.Load())
	}
	f.allowLocal(t)
	w = f.call(h, "POST", f.path("execute"), string(body))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "private API fixture") {
		t.Fatal(w.Code, w.Body.String())
	}
	// This is exactly the pointer lent to a workflow adapter; it shares history,
	// cookie ownership, guard, secret bindings and shutdown admission with HTTP.
	a, e := f.tokens.Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.executor.ExecuteFor(context.Background(), f.workspace, apiclient.Actor{UserID: a.EffectiveUser.ID, Agent: true}, apiclient.ExecuteRequest{Method: "GET", URL: peer.URL}); e != nil {
		t.Fatal(e)
	}
	if sends.Load() != 2 {
		t.Fatal("unexpected sends", sends.Load())
	}
	for _, tc := range []struct {
		method, path string
		want         int
	}{{"GET", f.path("history"), 200}, {"HEAD", f.path("collections"), 200}, {"PUT", f.path("execute"), 405}, {"POST", f.path("grpc/describe"), 418}, {"POST", f.path("oauth2/token"), 418}, {"POST", f.path("requests/x/execute"), 415}, {"GET", f.path("collections/"), 418}} {
		w = f.call(h, tc.method, tc.path, "")
		if w.Code != tc.want || (tc.method == "HEAD" && w.Body.Len() != 0) {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	if e = r.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e = r.executor.Execute(context.Background(), f.workspace, a.EffectiveUser.ID, apiclient.ExecuteRequest{Method: "GET", URL: peer.URL}); !errors.Is(e, apiclient.ErrExecutorClosed) {
		t.Fatal("borrowed executor outlived owner admission", e)
	}
	if e = f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e = f.secret.Put("after-close", "fixture"); e != nil {
		t.Fatal(e)
	}
}
func TestAPIClientHostSourceAdmissionAndAuthority(t *testing.T) {
	f := newAPIClientHostFixture(t)
	r := f.compose(t, context.Background())
	a, e := f.tokens.Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	actorCall := func(actor auth.Context, method, path, body string) *httptest.ResponseRecorder {
		req := f.request(method, path, body)
		req = req.WithContext(context.WithValue(req.Context(), resolvedFeatureKey{}, actor))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	sid := "missing-agent-row"
	a.ManagedSessionID = &sid
	a.Scope = &auth.SessionScope{SessionID: "s", OTPPending: true}
	w := actorCall(a, "POST", f.path("collections"), "{")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "read-only") {
		t.Fatal("readonly must precede scope/body", w.Code, w.Body.String())
	}
	a.MCPOnly = true
	w = actorCall(a, "POST", f.path("collections"), "{")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "mcp-restricted") {
		t.Fatal(w.Code, w.Body.String())
	}
	a.MCPOnly = false
	a.ManagedSessionID = nil
	w = actorCall(a, "POST", f.path("collections"), "{")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "email-OTP") {
		t.Fatal(w.Code, w.Body.String())
	}
	user, e := identity.New(f.store).Create(context.Background(), "api-viewer", "private-hash", "Viewer", false)
	if e != nil {
		t.Fatal(e)
	}
	a = auth.Context{EffectiveUser: user}
	w = actorCall(a, "GET", f.path("collections"), "")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "requires api_client:view") {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = access.NewGrantsRepo(f.store).SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	w = actorCall(a, "GET", f.path("collections"), "")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "not a member") {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = f.store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES(?,?,'viewer')`, f.workspace, user.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	w = actorCall(a, "GET", f.path("collections"), "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = actorCall(a, "POST", f.path("collections"), "{")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "requires api_client:edit") {
		t.Fatal(w.Code, w.Body.String())
	}
	req := f.request("HEAD", f.path("requests/%FF"), "")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 400 || w.Body.Len() != 0 {
		t.Fatal("HEAD extractor body leaked", w.Code, w.Body.String())
	}
}
func TestAPIClientHostCloseInterruptsAndJoinsOriginalBody(t *testing.T) {
	f := newAPIClientHostFixture(t)
	r := f.compose(t, context.Background())
	deadline := new(atomic.Bool)
	b := &notificationHostJoinBody{notificationHostBody: newNotificationHostBody(), started: make(chan struct{}), mayReturn: make(chan struct{}), deadline: deadline}
	defer b.notificationHostBody.Close()
	defer func() {
		select {
		case <-b.mayReturn:
		default:
			close(b.mayReturn)
		}
	}()
	req := f.request("POST", f.path("collections"), "")
	req.Body = b
	req.Header.Set("Content-Type", "application/json")
	actual := r.handler
	var substitute atomic.Bool
	r.handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		req.Body = notificationWrappedBody{req.Body, &substitute}
		actual.ServeHTTP(w, req)
	})
	w := &notificationHostWriter{ResponseRecorder: httptest.NewRecorder(), deadline: deadline, wrote: make(chan struct{})}
	handled := make(chan struct{})
	go func() { defer close(handled); r.ServeHTTP(w, req) }()
	select {
	case <-b.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("body not entered")
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case <-b.started:
	case <-time.After(3 * time.Second):
		t.Fatal("body not interrupted")
	}
	if b.beforeDeadline.Load() || substitute.Load() {
		t.Fatal("incorrect transport interruption")
	}
	select {
	case <-closed:
		t.Fatal("Close failed to join callback")
	case <-time.After(30 * time.Millisecond):
	}
	close(b.mayReturn)
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close hung")
	}
	<-handled
	untouched := newNotificationHostBody()
	defer untouched.Close()
	req = f.request("POST", f.path("collections"), "")
	req.Body = untouched
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req)
	if w2.Code != 503 {
		t.Fatal(w2.Code)
	}
	untouchedNotificationHostBody(t, untouched)
}
func TestAPIClientHostMarkerBeforeExecutorActivation(t *testing.T) {
	f := newAPIClientHostFixture(t)
	if e := os.WriteFile(filepath.Join(f.dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	if r, e := composeAPIClient(context.Background(), f.store, f.tokens, f.policy, f.bus, f.secret, f.guard); r != nil || e == nil || !strings.Contains(e.Error(), "validation-only") {
		t.Fatal(r, e)
	}
}

// Source policy.rs uses method == GET for ApiClient's feature rung. HEAD runs
// the GET handler/Viewer workspace check but still needs the Edit feature grant.
func TestAPIClientHostSourceHEADFeatureEditAndViewerRole(t *testing.T) {
	f := newAPIClientHostFixture(t)
	r := f.compose(t, context.Background())
	user, e := identity.New(f.store).Create(context.Background(), "api-head-viewer", "private-hash", "Viewer", false)
	if e != nil {
		t.Fatal(e)
	}
	token, e := f.tokens.Issue(context.Background(), user.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = workspaces.New(f.store).SetMember(context.Background(), f.workspace, user.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	grants := access.NewGrantsRepo(f.store)
	if e = grants.SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	invoke := func(method string) *httptest.ResponseRecorder {
		request := f.request(method, f.path("collections"), "")
		request.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, request)
		return w
	}
	if w := invoke("GET"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := invoke("HEAD"); w.Code != 403 || w.Body.Len() != 0 {
		t.Fatal("source HEAD must require Edit feature", w.Code, w.Body.String())
	}
	if e = grants.SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	if w := invoke("HEAD"); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal("HEAD workspace role should remain Viewer", w.Code, w.Body.String())
	}
}
