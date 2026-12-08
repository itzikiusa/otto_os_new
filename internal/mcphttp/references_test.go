package mcphttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mcp/agentrefs"
	"otto/internal/mcp/selfcall"
	"otto/internal/netguard"
	"otto/internal/sessionsrepo"
	"otto/internal/sourcehttp"
	"otto/internal/workspacehttp"
	"otto/internal/workspaces"
	"strings"
	"testing"
	"time"
)

type referencesFixture struct {
	base      *fixture
	handler   http.Handler
	authority *auth.Repo
	cache     *selfcall.Cache
}

func newReferencesFixture(t *testing.T) *referencesFixture {
	t.Helper()
	base := newFixture(t)
	authority := auth.New(base.store)
	resolve := func(r *http.Request) (auth.Context, error) {
		return authority.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}
	// The source workspace-list route is feature-exempt and uses actual membership
	// rows. The outer test guard observes cancellation; native policy/repo own RBAC.
	native, err := workspacehttp.New(workspacehttp.Options{Repo: workspaces.New(base.store), Resolve: resolve, Policy: workspacehttp.NewPolicy(base.store, func(r *http.Request, _ auth.Context, _ string) error { return r.Context().Err() }), Home: func() (string, bool) { return t.TempDir(), true }})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(native)
	t.Cleanup(server.Close)
	cache, err := selfcall.New(context.Background(), selfcall.Options{Store: base.store, Auth: authority})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cache.Close)
	pool, err := sourcehttp.New(sourcehttp.ConnectionFactory(&http.Transport{DisableCompression: true}), sourcehttp.Options{IdleTimeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.CloseIdleConnections)
	service, err := agentrefs.NewService(agentrefs.Options{Cache: cache, Client: &http.Client{Transport: pool, CheckRedirect: netguard.SourceRedirectPolicy}, BaseURL: server.URL, Sessions: sessionsrepo.New(base.store)})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewReferences(ReferencesOptions{Service: service, Resolve: resolve, Guard: func(r *http.Request, _ auth.Context, pattern string) error {
		if pattern != "/api/v1/refs/directory" && pattern != "/api/v1/refs/resolve" {
			return core.Error{Kind: core.Forbidden, Detail: "unknown test admission route"}
		}
		return r.Context().Err()
	}})
	if err != nil {
		t.Fatal(err)
	}
	return &referencesFixture{base: base, handler: handler, authority: authority, cache: cache}
}
func (f *referencesFixture) request(t *testing.T, token, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, "http://fixture"+path, nil)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response := httptest.NewRecorder()
	f.handler.ServeHTTP(response, request)
	return response
}
func TestReferencesHTTPActualWorkspaceEndpointWithoutMCPFeatureGrant(t *testing.T) {
	t.Parallel()
	f := newReferencesFixture(t)
	if _, err := f.base.store.Writer.Exec(`DELETE FROM user_feature_grants WHERE user_id='viewer'`); err != nil {
		t.Fatal(err)
	}
	response := f.request(t, f.base.tokens["viewer"], "GET", "/api/v1/refs/directory?kind=workspace")
	if response.Code != 200 {
		t.Fatal("source feature-exempt refs blocked", response.Code, response.Body.String())
	}
	var value struct {
		Kind           string
		Items          []map[string]any
		WorkspaceCount int `json:"workspace_count"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	if value.Kind != "workspace" || len(value.Items) != 1 || value.Items[0]["id"] != "ws" || value.Items[0]["my_role"] != "viewer" || value.WorkspaceCount != 1 {
		t.Fatal("real native membership directory changed")
	}
	response = f.request(t, f.base.tokens["viewer"], "GET", "/api/v1/refs/resolve?kind=workspace&ref=fixture")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"matched_by":"name"`) || !strings.Contains(response.Body.String(), `"id":"ws"`) {
		t.Fatal(response.Code, response.Body.String())
	}
	response = f.request(t, f.base.tokens["outsider"], "GET", "/api/v1/refs/directory?kind=workspace")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"items":[]`) {
		t.Fatal("directory widened actual native membership", response.Code, response.Body.String())
	}
	response = f.request(t, f.base.tokens["viewer"], "GET", "/api/v1/refs/directory?kind=workflow")
	if response.Code != 404 || !strings.Contains(response.Body.String(), "no such route") {
		t.Fatal("missing actual backend fabricated empty success", response.Code, response.Body.String())
	}
}
func TestReferencesHTTPSourceQueryExtractionAndMethodBehavior(t *testing.T) {
	t.Parallel()
	f := newReferencesFixture(t)
	for _, tt := range []struct {
		path    string
		status  int
		snippet string
	}{
		{"/api/v1/refs/directory", 400, "missing field `kind`"},
		{"/api/v1/refs/directory?kind=workspace&kind=workflow", 400, "duplicate field `kind`"},
		{"/api/v1/refs/resolve?kind=workspace&arg=a&arg=b", 400, "duplicate field `arg`"},
		{"/api/v1/refs/directory?kind=nope", 400, "unknown kind 'nope'"},
		{"/api/v1/refs/directory?kind=workspace&unknown=x&unknown=y", 200, `"kind":"workspace"`},
	} {
		response := f.request(t, f.base.tokens["viewer"], "GET", tt.path)
		if response.Code != tt.status || !strings.Contains(response.Body.String(), tt.snippet) {
			t.Fatal(tt.path, response.Code, response.Body.String())
		}
	}
	if response := f.request(t, f.base.tokens["viewer"], "POST", "/api/v1/refs/directory?kind=workspace"); response.Code != 405 || response.Header().Get("Allow") != "GET,HEAD" {
		t.Fatal("source refs mounted non-GET")
	}
	if response := f.request(t, f.base.tokens["viewer"], "HEAD", "/api/v1/refs/directory?kind=workspace"); response.Code != 200 || response.Body.Len() != 0 {
		t.Fatal("source HEAD response body")
	}
	if response := f.request(t, f.base.tokens["viewer"], "HEAD", "/api/v1/refs/directory"); response.Code != 400 || response.Body.Len() != 0 {
		t.Fatal("source HEAD query rejection body")
	}
	if response := f.request(t, "", "GET", "/api/v1/refs/directory?kind=workspace"); response.Code != 401 {
		t.Fatal("refs permitted unauthenticated lookup")
	}
}
func TestReferencesHTTPActualSessionPreferenceAndMCPRestrictedDenial(t *testing.T) {
	t.Parallel()
	f := newReferencesFixture(t)
	if _, err := f.base.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('ref-agent','ws','agent','shell','Fixture','idle','/outside','viewer','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	token, _, err := f.authority.IssueSessionAPIToken(context.Background(), "viewer", "ref-agent")
	if err != nil {
		t.Fatal(err)
	}
	response := f.request(t, token, "GET", "/api/v1/refs/directory?kind=workspace")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"current_workspace_id":"ws"`) {
		t.Fatal("actual session preference lost", response.Code, response.Body.String())
	}
	external, err := f.authority.IssueMCPToken(context.Background(), "viewer", nil)
	if err != nil {
		t.Fatal(err)
	}
	response = f.request(t, external, "GET", "/api/v1/refs/directory?kind=workspace")
	if response.Code != 403 || !strings.Contains(response.Body.String(), "discovery is not available") {
		t.Fatal("restricted MCP discovery widened", response.Code, response.Body.String())
	}
}
