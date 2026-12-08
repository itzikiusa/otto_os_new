package designhallhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/identity"
	"otto/internal/serdejson"
	"otto/internal/state"
	"strings"
	"testing"
)

type fixture struct {
	s             *state.Store
	service       *designhall.Service
	repo          *auth.Repo
	tokens, users map[string]string
	h             *Handler
}

// The source TestCtx adds this stricter HTML rule. It delegates every other
// format to the same concrete validator used by the production host.
type strictFixtureValidator struct{ ProductionValidator }

func (v strictFixtureValidator) ValidateContent(format string, b []byte) error {
	if format == "html" && strings.HasPrefix(string(b), "<script") {
		return core.Error{Kind: core.Invalid, Detail: "host validator refused"}
	}
	return v.ProductionValidator.ValidateContent(format, b)
}
func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	s, e := designHTTPFeatureOpen(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = s.Close() })
	f := &fixture{s: s, repo: auth.New(s), tokens: map[string]string{}, users: map[string]string{}, service: designhall.NewService(designhall.NewStore(s), t.TempDir(), nil)}
	for _, name := range []string{"root", "admin", "editor", "viewer", "outsider"} {
		u, e := identity.New(s).Create(ctx, name, "private-fixture-hash", name, name == "root")
		if e != nil {
			t.Fatal(e)
		}
		token, _, e := f.repo.IssueAPIToken(ctx, u.ID, nil)
		if e != nil {
			t.Fatal(e)
		}
		f.tokens[name] = token
		f.users[name] = u.ID
		cap := access.Edit
		if name == "admin" {
			cap = access.Admin
		}
		if name == "viewer" || name == "outsider" {
			cap = access.View
		}
		if e = access.NewGrantsRepo(s).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Design, Capability: cap}}); e != nil {
			t.Fatal(e)
		}
	}
	for _, id := range []string{"w1", "w-denied"} {
		if _, e = s.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES(?,?,?,'2026-01-01T00:00:00Z')`, id, id, t.TempDir()); e != nil {
			t.Fatal(e)
		}
	}
	for _, name := range []string{"admin", "editor", "viewer"} {
		role := "editor"
		if name == "admin" {
			role = "admin"
		}
		if name == "viewer" {
			role = "viewer"
		}
		if _, e = s.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w1',?,?)`, f.users[name], role); e != nil {
			t.Fatal(e)
		}
	}
	resolve := func(r *http.Request) (auth.Context, error) {
		return f.repo.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}
	guard := func(r *http.Request, a auth.Context, _ string) error {
		sid := a.ManagedSessionID
		if sid == nil {
			sid = a.MCPSessionID
		}
		if sid == nil || r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS" {
			return nil
		}
		var raw string
		if e := s.Reader.QueryRowContext(r.Context(), `SELECT meta_json FROM sessions WHERE id=?`, *sid).Scan(&raw); e != nil {
			return core.Error{Kind: core.Forbidden, Detail: "this agent session is read-only: it may read but not change anything"}
		}
		if _, e := serdejson.ParseValue([]byte(raw)); e != nil {
			return core.Error{Kind: core.Forbidden, Detail: "this agent session is read-only: it may read but not change anything"}
		}
		var m map[string]any
		if json.Unmarshal([]byte(raw), &m) != nil || m["read_only"] == true {
			return core.Error{Kind: core.Forbidden, Detail: "this agent session is read-only: it may read but not change anything"}
		}
		return nil
	}
	f.service.Store().EnsureFTS(ctx)
	f.h, e = New(Options{Service: f.service, Resolve: resolve, Policy: NewPolicy(s, guard), Validator: strictFixtureValidator{}})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func request(f *fixture, user, method, path, body, media string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://owned/api/v1"+path, strings.NewReader(body))
	if user != "" {
		r.Header.Set("Authorization", "Bearer "+f.tokens[user])
	}
	if media != "" {
		r.Header.Set("Content-Type", media)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func js(f *fixture, user, method, path, body string) *httptest.ResponseRecorder {
	return request(f, user, method, path, body, "application/json")
}
func code(t *testing.T, r *httptest.ResponseRecorder, want int) {
	t.Helper()
	if r.Code != want {
		t.Fatalf("got%d want%d: %s", r.Code, want, r.Body.String())
	}
}
func object(t *testing.T, r *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var o map[string]any
	if e := json.Unmarshal(r.Body.Bytes(), &o); e != nil {
		t.Fatal(e, r.Body.String())
	}
	return o
}
func created(t *testing.T, f *fixture, title, content string) (string, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"workspace_id": "w1", "format": "html", "title": title, "content": content})
	r := js(f, "editor", "POST", "/design/artifacts", string(body))
	code(t, r, 201)
	o := object(t, r)
	return o["artifact"].(map[string]any)["id"].(string), o["version"].(map[string]any)["id"].(string)
}
func TestActualAuthWorkspaceAndHEADFeatureBoundary(t *testing.T) {
	f := setup(t)
	id, _ := created(t, f, "Owned", "<p>safe</p>")
	path := "/design/artifacts/" + id
	code(t, js(f, "", "GET", path, ""), 401)
	code(t, js(f, "outsider", "GET", path, ""), 403)
	code(t, js(f, "viewer", "GET", path, ""), 200)
	r := js(f, "viewer", "HEAD", path, "")
	code(t, r, 403)
	if r.Body.Len() != 0 {
		t.Fatal("HEAD leaked error body")
	}
	r = js(f, "editor", "HEAD", path+"/content", "")
	code(t, r, 200)
	if r.Body.Len() != 0 {
		t.Fatal("HEAD leaked content")
	}
	code(t, js(f, "viewer", "PATCH", path, `{"title":"bad"}`), 403)
	code(t, js(f, "editor", "POST", "/design/artifacts", `{"workspace_id":"w-denied","format":"html","title":"Denied"}`), 403)
	code(t, js(f, "editor", "GET", "/design/admin/storage", ""), 403)
	code(t, js(f, "root", "GET", "/design/admin/storage", ""), 200)
	code(t, js(f, "root", "POST", "/design/admin/import", `{}`), 200)
	for _, p := range []string{"/design/artifacts/" + id + "/assist", "/design/artifacts/" + id + "/site/export"} {
		code(t, js(f, "root", "POST", p, `{}`), 404)
	}
}
