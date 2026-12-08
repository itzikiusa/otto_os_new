package projectshttp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/projectsrepo"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

type fixture struct {
	s        *state.Store
	repo     *projectsrepo.Repository
	tokens   *auth.Repo
	h        http.Handler
	ws       string
	users    map[string]identity.User
	creds    map[string]string
	guardErr error
	forced   *auth.Context
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "projects.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	f := &fixture{s: s, repo: projectsrepo.New(s), tokens: auth.New(s), users: map[string]identity.User{}, creds: map[string]string{}}
	for _, name := range []string{"admin", "alice", "bob", "outsider", "root"} {
		u, e := identity.New(s).Create(ctx, name, "private-hash", name, name == "root")
		if e != nil {
			t.Fatal(e)
		}
		f.users[name] = u
		token, e := f.tokens.Issue(ctx, u.ID)
		if e != nil {
			t.Fatal(e)
		}
		f.creds[name] = token
		if e = access.NewGrantsRepo(s).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
			t.Fatal(e)
		}
	}
	ws, e := workspaces.New(s).Create(ctx, "private", t.TempDir(), f.users["admin"].ID)
	if e != nil {
		t.Fatal(e)
	}
	f.ws = ws.ID
	for _, name := range []string{"admin", "alice", "bob"} {
		role := workspaces.Editor
		if name == "admin" {
			role = workspaces.Admin
		}
		if e = workspaces.New(s).SetMember(ctx, f.ws, f.users[name].ID, role); e != nil {
			t.Fatal(e)
		}
	}
	f.h, e = New(Options{Store: s, Repo: f.repo, Resolve: func(r *http.Request) (auth.Context, error) {
		if f.forced != nil {
			return *f.forced, nil
		}
		return f.tokens.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Guard: func(*http.Request, auth.Context, string) error { return f.guardErr }})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *fixture) call(method, path, user, body string) *httptest.ResponseRecorder {
	q := httptest.NewRequest(method, path, strings.NewReader(body))
	if user != "" {
		q.Header.Set("Authorization", "Bearer "+f.creds[user])
	}
	if body != "" {
		q.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, q)
	return w
}
func status(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("got%d want%d %s", w.Code, want, w.Body.String())
	}
}
func (f *fixture) project(t *testing.T) projectsrepo.Project {
	t.Helper()
	p, e := f.repo.Create(context.Background(), f.ws, f.users["alice"].ID, projectsrepo.ProjectInput{Name: "p"})
	if e != nil {
		t.Fatal(e)
	}
	return p
}
func session(t *testing.T, f *fixture, by string, p projectsrepo.Project, meta string) sessionmodel.Session {
	t.Helper()
	if meta == "" {
		meta = fmt.Sprintf(`{"project_id":%q}`, p.ID)
	}
	s, e := sessionsrepo.New(f.s).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.ws, Kind: sessionmodel.Agent, Provider: "codex", Title: "t", CWD: "/private-fixture", CreatedBy: f.users[by].ID, Meta: json.RawMessage(meta)})
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func ids(t *testing.T, w *httptest.ResponseRecorder) []string {
	t.Helper()
	status(t, w, 200)
	var rows []sessionmodel.Session
	if e := json.Unmarshal(w.Body.Bytes(), &rows); e != nil {
		t.Fatal(e)
	}
	out := []string{}
	for _, s := range rows {
		out = append(out, s.ID)
	}
	return out
}
func TestSourceSessionsShowOwnersTheirRowsAndAdminAll(t *testing.T) {
	f := setup(t)
	p := f.project(t)
	a := session(t, f, "alice", p, "")
	b := session(t, f, "bob", p, "")
	other := f.project(t)
	session(t, f, "alice", other, "")
	session(t, f, "alice", p, fmt.Sprintf(`{"project_id":%q,"aws":{"bad":true}}`, p.ID))
	path := "/api/v1/projects/" + p.ID + "/sessions"
	for _, tc := range []struct {
		user string
		want []string
	}{{"alice", []string{a.ID}}, {"bob", []string{b.ID}}, {"admin", []string{b.ID, a.ID}}} {
		got := ids(t, f.call("GET", path, tc.user, ""))
		if fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Fatal(tc.user, got, tc.want)
		}
	}
}
func TestExactRoutesCRUDCASAndNoDelete(t *testing.T) {
	f := setup(t)
	path := "/api/v1/workspaces/" + f.ws + "/projects"
	w := f.call("POST", path, "alice", `{"name":"  outside path ","repo_path":"/outside/workspace","references":["opaque://reference"]}`)
	status(t, w, 200)
	var p projectsrepo.Project
	if e := json.Unmarshal(w.Body.Bytes(), &p); e != nil {
		t.Fatal(e)
	}
	if p.Name != "outside path" || p.Status != "active" || p.SwarmID != nil || p.Artifacts == nil {
		t.Fatal(p)
	}
	single := "/api/v1/projects/" + p.ID
	status(t, f.call("GET", single, "bob", ""), 200)
	w = f.call("PUT", single, "alice", `{"name":"updated","context_version":1}`)
	status(t, w, 200)
	if e := json.Unmarshal(w.Body.Bytes(), &p); e != nil || p.ContextVersion != 2 || p.RepoPath != nil || len(p.References) != 0 {
		t.Fatal(p, e)
	}
	status(t, f.call("PUT", single, "alice", `{"name":"stale","context_version":1}`), 409)
	for _, tc := range []struct {
		method, path string
		code         int
	}{{"DELETE", single, 405}, {"PATCH", single, 405}, {"POST", single + "/sessions", 405}, {"GET", path + "/", 404}, {"GET", "/api/v1/projects//sessions", 404}, {"GET", single + "/delete", 404}} {
		status(t, f.call(tc.method, tc.path, "root", ""), tc.code)
	}
	w = f.call("HEAD", single, "alice", "")
	status(t, w, 200)
	if w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatal(w.Body.String(), w.Header())
	}
}
func TestGlobalAdmissionBeforeExtractorsAndHandlerRoleAfterJSON(t *testing.T) {
	f := setup(t)
	p := f.project(t)
	path := "/api/v1/projects/" + p.ID
	status(t, f.call("PUT", path, "outsider", `{"name":2}`), 422)
	status(t, f.call("PUT", path, "outsider", `{"name":"valid","context_version":1}`), 403)
	status(t, f.call("PUT", "/api/v1/projects/missing", "alice", `{"name":2}`), 422)
	status(t, f.call("GET", "/api/v1/projects/missing/sessions?limit=bad", "alice", ""), 400)
	f.guardErr = core.Error{Kind: core.Forbidden, Detail: "source read-only"}
	status(t, f.call("PUT", path, "alice", `{`), 403)
	f.guardErr = nil
	if e := access.NewGrantsRepo(f.s).SetGrants(context.Background(), f.users["alice"].ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, f.call("GET", path, "alice", ""), 200)
	w := f.call("HEAD", path, "alice", "")
	status(t, w, 403)
	if w.Body.Len() != 0 {
		t.Fatal(w.Body.String())
	}
	status(t, f.call("PUT", path, "alice", `{`), 403)
	a := auth.Context{EffectiveUser: f.users["root"], RealUser: f.users["root"], MCPOnly: true}
	f.forced = &a
	f.guardErr = core.Error{Kind: core.Forbidden, Detail: "guard must run after MCP"}
	w = f.call("GET", path, "root", "")
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "mcp-restricted") {
		t.Fatal(w.Body.String())
	}
}
func TestQueryFlattenAndEncodedPathSemantics(t *testing.T) {
	f := setup(t)
	p := f.project(t)
	path := "/api/v1/projects/" + p.ID
	for _, suffix := range []string{"?limit=%2B1", "?limit=-5", "?unknown=ignored&limit=1"} {
		status(t, f.call("GET", path+"/sessions"+suffix, "alice", ""), 200)
	}
	for _, suffix := range []string{"?limit=1&limit=2", "?limit=1.0", "?limit=9223372036854775808"} {
		status(t, f.call("GET", path+"/sessions"+suffix, "alice", ""), 400)
	}
	for _, raw := range []string{`{"name":"n","context_version":1,"context_version":1}`, `{"name":"n","context_version":1.0}`} {
		status(t, f.call("PUT", path, "alice", raw), 422)
	}
	// Flatten buffers unknown fields as Serde Content: a lone surrogate is a JSON syntax rejection (400), not a typed-field Data rejection.
	status(t, f.call("PUT", path, "alice", `{"name":"n","context_version":1,"unknown":"\ud800"}`), 400)
	status(t, f.call("GET", "/api/v1/projects/%FF", "root", ""), 400)
	if _, e := f.s.Writer.Exec(`UPDATE swarm_projects SET id='a/b' WHERE id=?`, p.ID); e != nil {
		t.Fatal(e)
	}
	status(t, f.call("GET", "/api/v1/projects/a%2Fb", "alice", ""), 200)
}
func TestSessionPagesContinueBeyondDeniedRows(t *testing.T) {
	f := setup(t)
	p := f.project(t)
	good := session(t, f, "alice", p, "")
	ctx := context.Background()
	tx, e := f.s.Writer.BeginTx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 201; i++ {
		_, e = tx.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json)VALUES(?,?,'agent','codex','t','idle','/fixture',?,'2026-01-01T00:00:00Z','2099-01-01T00:00:00Z',?)`, fmt.Sprintf("hidden-%03d", i), f.ws, f.users["alice"].ID, fmt.Sprintf(`{"project_id":%q,"aws":{}}`, p.ID))
		if e != nil {
			tx.Rollback()
			t.Fatal(e)
		}
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	got := ids(t, f.call("GET", "/api/v1/projects/"+p.ID+"/sessions?limit=1", "alice", ""))
	if fmt.Sprint(got) != fmt.Sprint([]string{good.ID}) {
		t.Fatal(got)
	}
}
func TestConstructorRequiresActualSameStateAndGuard(t *testing.T) {
	f := setup(t)
	if _, e := New(Options{}); e == nil {
		t.Fatal("missing dependencies accepted")
	}
	if _, e := New(Options{Store: f.s, Repo: f.repo, Resolve: func(*http.Request) (auth.Context, error) { return auth.Context{}, nil }}); e == nil {
		t.Fatal("nil guard accepted")
	}
}
