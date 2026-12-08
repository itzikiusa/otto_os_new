package apiclienthttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/apiclient/oauth"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/netguard"
	"otto/internal/secrets"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type oauthHTTPPolicy struct{ store *state.Store }

func (p oauthHTTPPolicy) Authorize(r *http.Request, a auth.Context, _ string) error {
	cap := access.Edit
	if r.Method == "GET" {
		cap = access.View
	}
	return access.NewGrantsRepo(p.store).CheckGlobal(r.Context(), a.EffectiveUser, access.ApiClient, cap, "requires api_client:"+cap.String())
}
func (p oauthHTTPPolicy) Workspace(ctx context.Context, a auth.Context, wid string, role auth.Role) error {
	return access.NewRoleChecker(p.store).Check(ctx, a.EffectiveUser, wid, role)
}

type oauthHTTPFixture struct {
	store   *state.Store
	service *oauth.Service
	repo    *apiclient.Repository
	secrets *secrets.FileStore
	handler http.Handler
	tokens  map[string]string
	users   map[string]identity.User
	request apiclient.Request
}

func privateOAuthHTTP(t *testing.T, tokenURL string) *oauthHTTPFixture {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = s.Close() })
	f := &oauthHTTPFixture{store: s, repo: apiclient.NewRepository(s), secrets: secrets.NewFileStore(t.TempDir()), tokens: map[string]string{}, users: map[string]identity.User{}}
	repo := auth.New(s)
	for _, name := range []string{"root", "editor", "viewer", "outsider"} {
		u, e := identity.New(s).Create(ctx, "oauth-"+name, "private-fixture-hash", name, name == "root")
		if e != nil {
			t.Fatal(e)
		}
		token, _, e := repo.IssueAPIToken(ctx, u.ID, nil)
		if e != nil {
			t.Fatal(e)
		}
		f.tokens[name], f.users[name] = token, u
		if e = access.NewGrantsRepo(s).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.Edit}}); e != nil {
			t.Fatal(e)
		}
	}
	_, e = s.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at,settings_json)VALUES('w','OAuth',?,'2026-01-01T00:00:00Z','{"api_client":{"allow_local":true}}')`, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"editor", "viewer"} {
		_, e = s.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w',?,?)`, f.users[name].ID, name)
		if e != nil {
			t.Fatal(e)
		}
	}
	f.request, e = f.repo.SaveSecureRequest(ctx, "w", "", apiclient.UpsertRequest{Name: "OAuth", Method: "GET", URL: "https://api.example", Auth: map[string]any{"type": "oauth2", "grant": "authorization_code", "authorization_url": "https://auth.example/start", "token_url": tokenURL, "client_id": "client", "client_secret": "private-client"}}, f.secrets)
	if e != nil {
		t.Fatal(e)
	}
	f.service, e = oauth.New(oauth.Options{Context: ctx, Store: s, Secrets: f.secrets, Guard: &netguard.Guard{}, BaseURL: "http://127.0.0.1:7711"})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = f.service.Close(context.Background()) })
	resolve := func(r *http.Request) (auth.Context, error) {
		a, e := repo.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if e != nil {
			return a, e
		}
		human := a.Scope == nil && a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly
		read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
		*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
		if a.MCPOnly {
			return a, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"}
		}
		if !read && a.ManagedSessionID != nil {
			var raw string
			if e = s.Reader.QueryRowContext(r.Context(), `SELECT meta_json FROM sessions WHERE id=?`, *a.ManagedSessionID).Scan(&raw); e != nil || strings.Contains(raw, `"read_only":true`) {
				return a, core.Error{Kind: core.Forbidden, Detail: "read-only"}
			}
		}
		return a, nil
	}
	f.handler, e = NewOAuth(OAuthOptions{Store: s, Service: f.service, Resolve: resolve, Policy: oauthHTTPPolicy{s}})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *oauthHTTPFixture) call(user, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if user != "" {
		r.Header.Set("Authorization", "Bearer "+f.tokens[user])
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}
func TestOAuthHTTPActualAuthorizationOwnerAndPublicCallback(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("code_verifier") == "" {
			t.Error("noPKCE")
		}
		_, _ = w.Write([]byte(`{"access_token":"private-access"}`))
	}))
	defer peer.Close()
	f := privateOAuthHTTP(t, peer.URL)
	start := f.call("editor", "POST", "/api/v1/workspaces/w/api-client/oauth2/authorize", `{"request_id":"`+f.request.ID+`"}`)
	if start.Code != 200 {
		t.Fatal(start.Code, start.Body.String())
	}
	var out oauth.StartResponse
	if e := json.Unmarshal(start.Body.Bytes(), &out); e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/workspaces/w/api-client/oauth2/flows/" + out.FlowID
	for _, c := range []struct {
		user string
		code int
	}{{"editor", 200}, {"root", 404}, {"viewer", 403}, {"outsider", 403}, {"", 401}} {
		w := f.call(c.user, "GET", base, "")
		if w.Code != c.code {
			t.Fatal(c, w.Code, w.Body.String())
		}
	}
	callback := "/api/v1/api-client/oauth2/callback?state=" + url.QueryEscape(out.FlowID) + "&code=private-code"
	w := f.call("", "GET", callback, "")
	if w.Code != 200 || w.Body.String() != oauth.SuccessHTML || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("editor", "GET", base, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"completed"`) || strings.Contains(w.Body.String(), "private-") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("", "GET", callback, "")
	if w.Body.String() != oauth.ExpiredHTML {
		t.Fatal("replay", w.Body.String())
	}
	w = f.call("editor", "HEAD", base, "")
	if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatal("HEAD", w.Code, w.Header())
	}
}
func TestOAuthHTTPSourceExtractorAndRoleOrdering(t *testing.T) {
	f := privateOAuthHTTP(t, "http://127.0.0.1:9")
	base := "/api/v1/workspaces/w/api-client/oauth2/authorize"
	for _, c := range []struct {
		user, body string
		status     int
	}{{"", `{`, 401}, {"viewer", `{`, 400}, {"viewer", `{"request_id":"x"}`, 403}, {"editor", `{"Request_id":"x"}`, 422}, {"editor", `{"request_id":"x","request_id":"y"}`, 422}, {"editor", `{"request_id":null}`, 422}} {
		w := f.call(c.user, "POST", base, c.body)
		if w.Code != c.status {
			t.Fatal(c, w.Code, w.Body.String())
		}
	}
	for _, c := range []struct {
		path   string
		status int
	}{{"/api/v1/api-client/oauth2/callback", 400}, {"/api/v1/api-client/oauth2/callback?state=x&state=y", 400}, {"/api/v1/api-client/oauth2/callback?state=x&code=a&code=b", 400}, {"/api/v1/api-client/oauth2/callback?state=", 200}, {"/api/v1/workspaces/w/api-client/oauth2/authorize/", 404}} {
		w := f.call("", "GET", c.path, "")
		if w.Code != c.status {
			t.Fatal(c, w.Code, w.Body.String())
		}
	}
	if w := f.call("", "HEAD", "/api/v1/api-client/oauth2/callback?state=missing", ""); w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatal(w.Code, w.Header())
	}
}
func TestOAuthHTTPDirectTokenActualPermissionAndWire(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "private-refresh" {
			t.Error("refreshform")
		}
		_, _ = w.Write([]byte(`{"access_token":"private-access","number":1e0}`))
	}))
	defer peer.Close()
	f := privateOAuthHTTP(t, peer.URL)
	raw := `{"grant":"refresh_token","token_url":"` + peer.URL + `","refresh_token":"private-refresh"}`
	w := f.call("editor", "POST", "/api/v1/workspaces/w/api-client/oauth2/token", raw)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"number":1.0`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("viewer", "POST", "/api/v1/workspaces/w/api-client/oauth2/token", raw)
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestOAuthHTTPBrowserDisconnectDoesNotCancelAcceptedCallback(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		_, _ = w.Write([]byte(`{"access_token":"private-persisted"}`))
	}))
	defer peer.Close()
	f := privateOAuthHTTP(t, peer.URL)
	start := f.call("editor", "POST", "/api/v1/workspaces/w/api-client/oauth2/authorize", `{"request_id":"`+f.request.ID+`"}`)
	var out oauth.StartResponse
	if e := json.Unmarshal(start.Body.Bytes(), &out); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("GET", "/api/v1/api-client/oauth2/callback?state="+out.FlowID+"&code=code", nil).WithContext(ctx)
	returned := make(chan struct{})
	go func() { defer close(returned); f.handler.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("callbacknotstarted")
	}
	cancel()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("disconnectedhandlerdidnotreturn")
	}
	close(release)
	deadline := time.Now().Add(time.Second)
	for {
		status, e := f.service.Status(context.Background(), "w", f.users["editor"], out.FlowID)
		if e != nil {
			t.Fatal(e)
		}
		if status.Status == "completed" {
			break
		}
		if status.Status == "failed" || time.Now().After(deadline) {
			t.Fatal(status)
		}
		time.Sleep(time.Millisecond)
	}
}
