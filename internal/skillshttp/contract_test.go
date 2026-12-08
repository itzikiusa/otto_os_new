package skillshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSourceGoldenTags(t *testing.T) {
	q := skillmodel.GoldenTaskReq{Name: " task ", Tags: []string{"go", "auth", "go", "auth", "db"}}
	in := goldenInput(q)
	if !reflect.DeepEqual(in.Tags, []string{"go", "auth", "db"}) || in.Name != "task" {
		t.Fatal(in)
	}
}
func TestHTTPActualGoldenCRUDAndAvailableRegistration(t *testing.T) {
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "skills.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	user, e := identity.New(s).Create(ctx, "owner", "unused", "Owner", true)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(s).Create(ctx, "private", t.TempDir(), user.ID)
	if e != nil {
		t.Fatal(e)
	}
	options := Options{Store: s, Roles: access.NewRoleChecker(s), Grants: access.NewGrantsRepo(s), Golden: skillrepo.NewGoldenTasks(s), Matrices: skillrepo.NewMatrices(s), Evals: skillrepo.NewEvals(s), Resolve: func(*http.Request) (auth.Context, error) { return auth.Context{EffectiveUser: user}, nil }, Guard: func(*http.Request, auth.Context, string) error { return nil }}
	h, e := New(options)
	if e != nil {
		t.Fatal(e)
	}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := call("POST", "/api/v1/workspaces/"+ws.ID+"/golden-tasks", `{"name":" private ","prompt":" original prompt ","tags":["go","go","GO"]}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var g skillmodel.GoldenTask
	if e = json.Unmarshal(w.Body.Bytes(), &g); e != nil {
		t.Fatal(e)
	}
	if g.Name != "private" || g.Prompt != " original prompt " || g.RepoKey != ws.ID || g.Origin != "manual" || !reflect.DeepEqual(g.Tags, []string{"go", "GO"}) {
		t.Fatal(g)
	}
	path := "/api/v1/golden-tasks/" + g.ID
	w = call("PUT", path, `{"name":" ","prompt":""}`)
	if w.Code != 200 {
		t.Fatal("source update allows blank values", w.Code, w.Body.String())
	}
	w = call("HEAD", path, "")
	if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "0" {
		t.Fatal("HEAD", w.Code, w.Body.String(), w.Header())
	}
	w = call("DELETE", path, "")
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("GET", path, "")
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, p := range []string{"/api/v1/skill-evaluations/fake/cancel", "/api/v1/skill-reviews/fake", "/api/v1/golden-tasks/fake/run", "/api/v1/eval-matrices/fake/cancel"} {
		if h.Handles(httptest.NewRequest("POST", p, nil)) {
			t.Fatal("unavailable operation registered", p)
		}
	}
	if len(HTTPBindings()) != 33 {
		t.Fatal("source route inventory", len(HTTPBindings()))
	}
}
