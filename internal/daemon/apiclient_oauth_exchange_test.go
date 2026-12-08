package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/apiclient"
	"otto/internal/apiclient/oauth"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAPIClientOAuthHostActualPublicPKCEExchangeSharedRESTCredentials(t *testing.T) {
	f, rest, r := newOAuthRuntimeFixture(t)
	f.allowLocal(t)
	var tokens, resources atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/token" {
			tokens.Add(1)
			if e := req.ParseForm(); e != nil {
				t.Error(e)
			}
			if req.Form.Get("grant_type") != "authorization_code" || req.Form.Get("client_secret") != "private-client" || req.Form.Get("redirect_uri") != "http://127.0.0.1:7718/api/v1/api-client/oauth2/callback" || len(req.Form.Get("code_verifier")) != 43 {
				t.Error("actual PKCE form mismatch")
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"access_token":"private-host-access","refresh_token":"private-host-refresh"}`)
			return
		}
		resources.Add(1)
		if req.Header.Get("Authorization") != "Bearer private-host-access" {
			t.Error("REST executor did not resolve token saved by browser flow")
		}
		io.WriteString(w, "private resource")
	}))
	defer peer.Close()
	q, e := rest.repo.SaveSecureRequest(context.Background(), f.workspace, "", apiclient.UpsertRequest{Name: "Owned PKCE", Method: "GET", URL: peer.URL + "/resource", Auth: map[string]any{"type": "oauth2", "grant": "authorization_code", "authorization_url": "https://auth.example/start", "token_url": peer.URL + "/token", "client_id": "client", "client_secret": "private-client"}}, f.secret)
	if e != nil {
		t.Fatal(e)
	}
	startResponse := f.call(r, "POST", f.path("oauth2/authorize"), `{"request_id":"`+q.ID+`"}`)
	var start oauth.StartResponse
	if e = json.Unmarshal(startResponse.Body.Bytes(), &start); e != nil || startResponse.Code != 200 {
		t.Fatal(startResponse.Code, e)
	}
	// An invalid bearer token must not be resolved by the public one-use callback.
	req := httptest.NewRequest("GET", "/api/v1/api-client/oauth2/callback?state="+start.FlowID+"&code=private-code", nil)
	req.Header.Set("Authorization", "Bearer invalid-private-bearer")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Authorization complete") {
		t.Fatal("public callback did not complete actual exchange", w.Code)
	}
	saved, e := rest.repo.GetRequest(context.Background(), f.workspace, q.ID)
	if e != nil {
		t.Fatal(e)
	}
	raw, ok, e := f.secret.Get(apiclient.RequestSecretRef(q.ID))
	if e != nil || !ok || !strings.Contains(raw, "private-host-access") || !strings.Contains(raw, "private-host-refresh") {
		t.Fatal("actual shared secret store not updated")
	}
	var stored string
	if e = f.store.Reader.QueryRow(`SELECT auth_json FROM api_requests WHERE id=?`, q.ID).Scan(&stored); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(stored, "private-host-access") || strings.Contains(stored, "private-host-refresh") {
		t.Fatal("token plaintext reached SQLite")
	}
	if e = r.Close(); e != nil {
		t.Fatal(e)
	}
	actor, e := f.tokens.Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	response, e := rest.executor.ExecuteFor(context.Background(), f.workspace, apiclient.Actor{UserID: actor.EffectiveUser.ID}, apiclient.ExecuteRequest{Method: "GET", URL: saved.URL, Auth: saved.Auth})
	if e != nil || response.Status != 200 || tokens.Load() != 1 || resources.Load() != 1 {
		t.Fatal("borrowed REST executor no longer uses actual saved OAuth token", e)
	}
}
func TestAPIClientOAuthHostCloseCancelsAcceptedPublicExchange(t *testing.T) {
	f, rest, r := newOAuthRuntimeFixture(t)
	f.allowLocal(t)
	entered, finished := make(chan struct{}), make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		io.Copy(io.Discard, req.Body)
		close(entered)
		<-req.Context().Done()
		close(finished)
	}))
	defer peer.Close()
	q, e := rest.repo.SaveSecureRequest(context.Background(), f.workspace, "", apiclient.UpsertRequest{Name: "Cancel PKCE", Method: "GET", URL: "https://api.example", Auth: map[string]any{"type": "oauth2", "grant": "authorization_code", "authorization_url": "https://auth.example/start", "token_url": peer.URL, "client_id": "client"}}, f.secret)
	if e != nil {
		t.Fatal(e)
	}
	response := f.call(r, "POST", f.path("oauth2/authorize"), `{"request_id":"`+q.ID+`"}`)
	var start oauth.StartResponse
	if e = json.Unmarshal(response.Body.Bytes(), &start); e != nil || response.Code != 200 {
		t.Fatal(response.Code, e)
	}
	handled := make(chan struct{})
	go func() {
		defer close(handled)
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/api-client/oauth2/callback?state="+start.FlowID+"&code=code", nil))
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("accepted exchange not started")
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("accepted callback not joined")
	}
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("public request not joined")
	}
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("actual token peer transport not canceled")
	}
}

// The real static callback is blocked in Write; cancellation must set a write
// deadline on the original transport before Close waits for request admission.
func TestReviewAPIClientOAuthHostCloseInterruptsAdmittedCallbackWrite(t *testing.T) {
	_, _, r := newOAuthRuntimeFixture(t)
	w := &reviewProofBlockedWriter{header: make(http.Header), entered: make(chan struct{}), release: make(chan struct{})}
	handled := make(chan struct{})
	go func() {
		defer close(handled)
		r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/api-client/oauth2/callback?state=missing", nil))
	}()
	defer func() { _ = w.SetWriteDeadline(time.Now()); <-handled }()
	select {
	case <-w.entered:
	case <-time.After(time.Second):
		t.Fatal("actual static callback did not reach response")
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(250 * time.Millisecond):
		_ = w.SetWriteDeadline(time.Now())
		<-closed
		t.Fatal("OAuth.Close did not interrupt and join admitted callback response write")
	}
	select {
	case <-handled:
	default:
		t.Fatal("Close returned before actual callback handler finished")
	}
}
