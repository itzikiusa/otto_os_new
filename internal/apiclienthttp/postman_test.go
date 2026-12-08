package apiclienthttp

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/apiclient"
	"otto/internal/apiclient/postmansync"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/dbdrivers/testwire"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

type postmanHTTPPolicy struct{ store *state.Store }

func (p postmanHTTPPolicy) Authorize(r *http.Request, a auth.Context, _ string) error {
	return access.NewGrantsRepo(p.store).CheckGlobal(r.Context(), a.EffectiveUser, access.ApiClient, access.Edit, "requires api_client:edit")
}
func (p postmanHTTPPolicy) Workspace(ctx context.Context, a auth.Context, wid string, role auth.Role) error {
	return access.NewRoleChecker(p.store).Check(ctx, a.EffectiveUser, wid, role)
}

type postmanHTTPFixture struct {
	store   *state.Store
	repo    *apiclient.Repository
	secrets *secrets.FileStore
	service *postmansync.Service
	handler http.Handler
	wid     string
	tokens  map[string]string
	hits    atomic.Int32
}

func privatePostmanHTTP(t *testing.T) *postmanHTTPFixture {
	t.Helper()
	ctx := context.Background()
	db, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = db.Close() })
	bus, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	f := &postmanHTTPFixture{store: db, repo: apiclient.NewRepository(db), secrets: secrets.NewFileStore(t.TempDir()), tokens: map[string]string{}}
	tokens := auth.New(db)
	users := map[string]identity.User{}
	for _, name := range []string{"root", "editor", "viewer", "outsider", "no-feature"} {
		u, e := identity.New(db).Create(ctx, "postman-"+name, "unused", name, name == "root")
		if e != nil {
			t.Fatal(e)
		}
		users[name] = u
		token, _, e := tokens.IssueAPIToken(ctx, u.ID, nil)
		if e != nil {
			t.Fatal(e)
		}
		f.tokens[name] = token
		if name != "no-feature" {
			if e = access.NewGrantsRepo(db).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.Edit}}); e != nil {
				t.Fatal(e)
			}
		}
	}
	ws, e := workspaces.New(db).Create(ctx, "Postman HTTP", t.TempDir(), users["editor"].ID)
	if e != nil {
		t.Fatal(e)
	}
	f.wid = ws.ID
	if _, e = db.Writer.Exec("INSERT INTO workspace_members(workspace_id,user_id,role) VALUES(?,?,'viewer')", ws.ID, users["viewer"].ID); e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(db).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "private", Title: "Private readonly", CWD: t.TempDir(), CreatedBy: users["editor"].ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	f.tokens["readonly"], _, e = tokens.IssueSessionAPIToken(ctx, users["editor"].ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	f.tokens["mcp"], e = tokens.IssueMCPToken(ctx, users["editor"].ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	f.tokens["share"], _, e = tokens.IssueShareToken(ctx, users["editor"].ID, row.ID, auth.Viewer, 600, nil)
	if e != nil {
		t.Fatal(e)
	}
	policy, e := agentpolicy.New(agentpolicy.Options{Store: db, Events: bus, BootID: "postman-private"})
	if e != nil {
		t.Fatal(e)
	}
	cert, roots := testwire.Certificate(t, "api.getpostman.com")
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		if r.Host != "api.getpostman.com" || r.Header.Get("X-Api-Key") != "private-key" {
			t.Error("source fixed endpoint/header lost")
		}
		fmt.Fprintf(w, `{"%s":[]}`, strings.TrimPrefix(r.URL.Path, "/"))
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	server.StartTLS()
	t.Cleanup(server.Close)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.TLSClientConfig = &tls.Config{RootCAs: roots}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "api.getpostman.com:443" {
			return nil, fmt.Errorf("refused unexpected private fixture origin")
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	f.service, e = postmansync.New(postmansync.Options{Context: ctx, Store: db, Repository: f.repo, Secrets: f.secrets, Transport: transport})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = f.service.Close(context.Background()) })
	resolve := func(r *http.Request) (auth.Context, error) {
		a, e := tokens.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if e != nil {
			return a, e
		}
		human := a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
		*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human}))
		if a.MCPOnly {
			return a, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token"}
		}
		id := a.ManagedSessionID
		if id == nil {
			id = a.MCPSessionID
		}
		if id != nil && !agentpolicy.ReadOnlyRouteAllowed(r.Method, "/api/v1/workspaces/{wid}/api-client/postman/sync") {
			ro := policy.SessionReadOnly(r.Context(), *id)
			if ro == nil || *ro {
				return a, core.Error{Kind: core.Forbidden, Detail: "this agent session is read-only"}
			}
		}
		return a, nil
	}
	f.handler, e = NewPostman(PostmanOptions{Store: db, Repository: f.repo, Service: f.service, Resolve: resolve, Policy: postmanHTTPPolicy{db}})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *postmanHTTPFixture) call(user, method, path, body string) *httptest.ResponseRecorder {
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
func TestPostmanHTTPSourceGuardsExtractionAndReturnOnly(t *testing.T) {
	f := privatePostmanHTTP(t)
	path := "/api/v1/workspaces/" + f.wid + "/api-client/postman/sync"
	for _, tc := range []struct {
		user, body string
		want       int
	}{
		{"", "{", 401}, {"mcp", "{", 403}, {"share", "{", 403}, {"readonly", "{", 403}, {"no-feature", "{", 403},
		{"viewer", "{", 400}, {"viewer", `{}`, 403}, {"outsider", `{"remember":null}`, 422}, {"outsider", `{}`, 403},
		{"editor", `{"api_key":3}`, 422}, {"editor", `[]`, 422}, {"editor", `[null]`, 400}, {"editor", `{"api_key":null,"future":"\ud800"}`, 400},
	} {
		w := f.call(tc.user, "POST", path, tc.body)
		if w.Code != tc.want {
			t.Errorf("source order %s %s: got%d want%d: %s", tc.user, tc.body, w.Code, tc.want, w.Body.String())
		}
	}
	if f.hits.Load() != 0 {
		t.Fatal("denied/malformed/no-key request reached upstream")
	}
	w := f.call("editor", "POST", path, `{"api_key":" private-key ","remember":true}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"remembered":true`) || f.hits.Load() != 2 {
		t.Fatal(w.Code, w.Body.String(), f.hits.Load())
	}
	if !strings.HasPrefix(w.Body.String(), `{"collections":[],"environments":[],"failed":[],"remembered":true}`) {
		t.Fatal("source response shape/order", w.Body.String())
	}
	for _, method := range []string{"GET", "HEAD", "OPTIONS"} {
		w = f.call("editor", method, path, "")
		if w.Code != 405 || w.Header().Get("Allow") != "POST" {
			t.Fatal("source method contract", method, w.Code, w.Header())
		}
	}
	w = f.call("editor", "POST", "/api/v1/workspaces/%FF/api-client/postman/sync", `{}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "Invalid UTF-8 in `wid`") {
		t.Fatal("path extractor order", w.Code, w.Body.String())
	}
	var n int
	if e := f.store.Reader.QueryRow("SELECT COUNT(*) FROM api_collections").Scan(&n); e != nil || n != 0 {
		t.Fatal("server imported returned documents", n, e)
	}
}
func TestPostmanHTTPOnlyConcreteRouteAndSameOwner(t *testing.T) {
	path := "/api/v1/workspaces/w/api-client/postman/sync"
	if !HandlesPostman(path) || !HandlesPostman("/api/v1/workspaces/a%2Fb/api-client/postman/sync") {
		t.Fatal("source route missing")
	}
	for _, bad := range []string{path + "/", path + "/more", "/api/v1/workspaces//api-client/postman/sync", "/api/v1/workspaces/w/api-client/postman/other"} {
		if HandlesPostman(bad) {
			t.Fatal("claimed nonexistent source route", bad)
		}
	}
	f := privatePostmanHTTP(t)
	_, e := NewPostman(PostmanOptions{Store: f.store, Repository: apiclient.NewRepository(f.store), Service: f.service, Resolve: func(*http.Request) (auth.Context, error) { return auth.Context{}, core.Error{Kind: core.Unauthorized} }, Policy: postmanHTTPPolicy{f.store}})
	if e == nil {
		t.Fatal("handler accepted another Repository instance")
	}
}
