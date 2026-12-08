package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/apiclient/oauth"
	"otto/internal/auth"
	"otto/internal/identity"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newOAuthRuntimeFixture(t *testing.T) (*apiClientHostFixture, *apiClientRuntime, *apiClientOAuthRuntime) {
	t.Helper()
	f := newAPIClientHostFixture(t)
	rest := f.compose(t, context.Background())
	r, e := composeAPIClientOAuth(context.Background(), f.store, f.tokens, f.policy, rest, f.secret, f.guard, apiClientOAuthHostOptions{APIOrigin: "http://127.0.0.1:7718"})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { r.Close() })
	return f, rest, r
}
func TestAPIClientOAuthHostActualPublicCallbackProtectedRoutesAndCapturedOrigin(t *testing.T) {
	f, rest, r := newOAuthRuntimeFixture(t)
	if r.executor != rest.executor {
		t.Fatal("borrowed executor replaced")
	}
	h := dispatchAPIClientOAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)
	for _, method := range []string{"GET", "HEAD"} {
		req := httptest.NewRequest(method, "/api/v1/api-client/oauth2/callback?state=missing", nil)
		if !publicAPIClientOAuth(req) {
			t.Fatal("source public callback misclassified")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 200 || (method == "HEAD" && w.Body.Len() != 0) || (method == "GET" && !strings.Contains(w.Body.String(), "expired")) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	for _, c := range []struct{ method, path string }{{"POST", f.path("oauth2/token")}, {"POST", f.path("oauth2/authorize")}, {"GET", f.path("oauth2/flows/missing")}} {
		req := httptest.NewRequest(c.method, c.path, nil)
		if publicAPIClientOAuth(req) {
			t.Fatal("protected route public")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 401 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	for _, c := range []struct{ method, path string }{{"POST", "/api/v1/api-client/oauth2/callback"}, {"GET", "/api/v1/api-client/oauth2/callback/"}, {"GET", "/api/v1/api-client/oauth2/callback%2f"}} {
		if publicAPIClientOAuth(httptest.NewRequest(c.method, c.path, nil)) {
			t.Fatal("callback exception widened")
		}
	}
	a, e := f.tokens.Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	q, e := apiclient.NewRepository(f.store).SaveSecureRequest(context.Background(), f.workspace, "", apiclient.UpsertRequest{Name: "OAuth", Method: "GET", URL: "https://api.example", Auth: map[string]any{"type": "oauth2", "grant": "authorization_code", "authorization_url": "https://auth.example/start", "token_url": "http://127.0.0.1:1/token", "client_id": "client", "client_secret": "private-fixture"}}, f.secret)
	if e != nil {
		t.Fatal(e)
	}
	f.allowLocal(t)
	req := f.request("POST", f.path("oauth2/authorize"), `{"request_id":"`+q.ID+`"}`)
	req.Host = "attacker.example"
	req.Header.Set("Forwarded", "host=attacker.example;proto=https")
	req.Header.Set("X-Forwarded-Host", "attacker.example")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var start oauth.StartResponse
	if e = json.Unmarshal(w.Body.Bytes(), &start); e != nil || w.Code != 200 || start.RedirectURI != "http://127.0.0.1:7718/api/v1/api-client/oauth2/callback" {
		t.Fatal(w.Code, w.Body.String(), e)
	}
	if w = f.call(h, "GET", f.path("oauth2/flows/")+start.FlowID, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = r.Close(); e != nil {
		t.Fatal(e)
	}
	if w = f.call(rest, "GET", f.path("collections"), ""); w.Code != 200 {
		t.Fatal("borrowed REST owner closed", w.Code)
	}
	if _, e = r.service.Start(context.Background(), f.workspace, a.EffectiveUser, q.ID); e == nil {
		t.Fatal("owned flow service remained open")
	}
}
func TestAPIClientOAuthHostActualGrantsAndManagedGuardOrdering(t *testing.T) {
	f, _, r := newOAuthRuntimeFixture(t)
	user, e := identity.New(f.store).Create(context.Background(), "oauth-host-editor", "private-hash", "Editor", false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES(?,?,'editor')`, f.workspace, user.ID); e != nil {
		t.Fatal(e)
	}
	actor := auth.Context{EffectiveUser: user, RealUser: user}
	callActor := func(method, path, body string) *httptest.ResponseRecorder {
		req := f.request(method, path, body)
		req = req.WithContext(context.WithValue(req.Context(), resolvedFeatureKey{}, actor))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	w := callActor("POST", f.path("oauth2/authorize"), "{")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "api_client:edit") {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = f.policy.grants.SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	w = callActor("GET", f.path("oauth2/flows/missing"), "")
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = callActor("HEAD", f.path("oauth2/flows/missing"), "")
	if w.Code != 403 || w.Body.Len() != 0 {
		t.Fatal("source HEAD feature rung", w.Code, w.Body.String())
	}
	sid := "absent-managed"
	actor.ManagedSessionID = &sid
	actor.Scope = &auth.SessionScope{SessionID: "scope", OTPPending: true}
	w = callActor("POST", f.path("oauth2/authorize"), "{")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "read-only") {
		t.Fatal("managed admission must precede share/body", w.Code, w.Body.String())
	}
}
func TestAPIClientOAuthHostCloseCancelsAndJoinsOriginalBody(t *testing.T) {
	f, _, r := newOAuthRuntimeFixture(t)
	deadline := new(atomic.Bool)
	body := &notificationHostJoinBody{notificationHostBody: newNotificationHostBody(), started: make(chan struct{}), mayReturn: make(chan struct{}), deadline: deadline}
	var once sync.Once
	release := func() { once.Do(func() { close(body.mayReturn) }) }
	defer release()
	defer body.notificationHostBody.Close()
	req := f.request("POST", f.path("oauth2/authorize"), "")
	req.Header.Set("Content-Type", "application/json")
	req.Body = body
	writer := &notificationHostWriter{ResponseRecorder: httptest.NewRecorder(), deadline: deadline, wrote: make(chan struct{})}
	handled := make(chan struct{})
	go func() { defer close(handled); r.ServeHTTP(writer, req) }()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		t.Fatal("body not entered")
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case <-body.started:
	case <-time.After(time.Second):
		t.Fatal("body not interrupted")
	}
	if body.beforeDeadline.Load() {
		t.Fatal("deadline must precede original body Close")
	}
	select {
	case <-closed:
		t.Fatal("Close returned before original body callback joined")
	case <-time.After(20 * time.Millisecond):
	}
	release()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not join")
	}
	<-handled
	w := f.call(r, "GET", f.path("oauth2/flows/missing"), "")
	if w.Code != 503 {
		t.Fatal("admission not fenced", w.Code)
	}
}
