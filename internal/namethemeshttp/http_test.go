package namethemeshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/namethemesrepo"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

type allowPolicy struct{}

func (allowPolicy) Authorize(*http.Request, auth.Context, string) error { return nil }
func fixture(t *testing.T) (http.Handler, *namethemesrepo.NameThemesRepo, identity.User, identity.User) {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "themes.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	u, e := identity.New(s).Create(context.Background(), "user", "fixture", "User", false)
	if e != nil {
		t.Fatal(e)
	}
	root, e := identity.New(s).Create(context.Background(), "root", "fixture", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	repo := namethemesrepo.New(s)
	h, e := New(Options{Repo: repo, Policy: allowPolicy{}, Resolve: func(r *http.Request) (auth.Context, error) {
		if r.Header.Get("X-User") == "none" {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		v := u
		if r.Header.Get("X-User") == "root" {
			v = root
		}
		return auth.Context{RealUser: v, EffectiveUser: v}, nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	return h, repo, u, root
}
func request(h http.Handler, method, path, body, user string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-User", user)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestSourceOwnerCRUDActiveAndList(t *testing.T) {
	h, repo, u, _ := fixture(t)
	w := request(h, "GET", "/api/v1/name-themes", "", "user")
	var list ThemesResponse
	if e := json.Unmarshal(w.Body.Bytes(), &list); e != nil || w.Code != 200 || list.Active != "footballers" || len(list.Themes) != 8 {
		t.Fatal(w.Code, w.Body.String(), e)
	}
	w = request(h, "POST", "/api/v1/name-themes", `{"label":" Family ","names":[""," Dad ","Dad","Mom"," ","Sis","A","B","C"]}`, "user")
	var created CustomThemeResponse
	if e := json.Unmarshal(w.Body.Bytes(), &created); e != nil || w.Code != 200 || created.Label != "Family" || len(created.Names) != 9 {
		t.Fatal(w.Code, w.Body.String(), e)
	}
	id := created.ID
	w = request(h, "GET", "/api/v1/name-themes", "", "user")
	json.Unmarshal(w.Body.Bytes(), &list)
	last := list.Themes[8]
	if last.Capacity != 7 || len(last.Sample) != 6 || last.Sample[0] != " Dad " {
		t.Fatal(last)
	}
	for _, method := range []string{"PUT", "DELETE"} {
		w = request(h, method, "/api/v1/name-themes/"+id, `{"label":"x","names":[]}`, "root")
		if w.Code != 404 {
			t.Fatal(method, w.Code, w.Body.String())
		}
	}
	w = request(h, "PUT", "/api/v1/name-themes/active", `{"theme_id":" `+id+` "}`, "user")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(h, "PUT", "/api/v1/name-themes/active", `{"theme_id":"`+id+`"}`, "root")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(h, "PUT", "/api/v1/name-themes/"+id, `["Edited",[]]`, "user")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"names":[]`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(h, "DELETE", "/api/v1/name-themes/"+id, "", "user")
	if w.Code != 204 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	v, e := repo.Active(context.Background(), u.ID)
	if e != nil || v == nil || *v != "none" {
		t.Fatal(v, e)
	}
}
func TestSourceValidationAndExtractor(t *testing.T) {
	h, _, _, _ := fixture(t)
	for _, tc := range []struct {
		method, path, body, user string
		status                   int
		contains                 string
	}{{"POST", "/api/v1/name-themes", `{"label":"\u0085","names":[]}`, "user", 400, "theme label is empty"}, {"PUT", "/api/v1/name-themes/active", `{"theme_id":"stale"}`, "user", 400, "unknown theme 'stale'"}, {"POST", "/api/v1/name-themes", `{"label":"x","names":null}`, "user", 422, "expected a sequence"}, {"POST", "/api/v1/name-themes", `{"label":"x","names":[null]}`, "user", 422, "expected a string"}, {"POST", "/api/v1/name-themes", `{"label":"x","label":"y","names":[]}`, "user", 422, "duplicate field"}, {"POST", "/api/v1/name-themes", `{"label":"x","names":["\ud800"]}`, "user", 400, "unexpected end of hex escape"}, {"GET", "/api/v1/name-themes", "", "none", 401, "unauthorized"}, {"GET", "/api/v1/name-themes/active", "", "user", 405, ""}, {"GET", "/api/v1/name-themes/x", "", "user", 405, ""}} {
		w := request(h, tc.method, tc.path, tc.body, tc.user)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.contains) {
			t.Fatalf("%#v got %d %s", tc, w.Code, w.Body.String())
		}
	}
	w := request(h, "POST", "/api/v1/name-themes", `{"label":"ok","names":[],"unknown":"\ud800"}`, "user")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(h, "HEAD", "/api/v1/name-themes", "", "user")
	if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestRequiredDependencies(t *testing.T) {
	if _, e := New(Options{}); e == nil {
		t.Fatal("missing dependencies accepted")
	}
}

func TestStaleSelectionAndEmptyNamesRemainSourceData(t *testing.T) {
	h, repo, u, root := fixture(t)
	ctx := context.Background()
	if e := repo.SetActive(ctx, u.ID, "vanished"); e != nil {
		t.Fatal(e)
	}
	w := request(h, "GET", "/api/v1/name-themes", "", "user")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"active":"vanished"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	a, e := repo.Create(ctx, u.ID, "A", nil)
	if e != nil {
		t.Fatal(e)
	}
	b, e := repo.Create(ctx, u.ID, "B", nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = repo.SetActive(ctx, u.ID, b.ID); e != nil {
		t.Fatal(e)
	}
	if e = repo.SetActive(ctx, root.ID, a.ID); e != nil {
		t.Fatal(e)
	}
	w = request(h, "DELETE", "/api/v1/name-themes/"+a.ID, "", "user")
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	active, _ := repo.Active(ctx, u.ID)
	other, _ := repo.Active(ctx, root.ID)
	if active == nil || *active != b.ID || other == nil || *other != a.ID {
		t.Fatal(active, other)
	}
	for _, id := range []string{"none", "footballers"} {
		w = request(h, "PUT", "/api/v1/name-themes/active", `[" `+id+` "]`, "user")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestSourceSelectionPersistsBeforeFailedResponse(t *testing.T) {
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "themes.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	u, e := identity.New(s).Create(ctx, "user", "fixture", "User", false)
	if e != nil {
		t.Fatal(e)
	}
	repo := namethemesrepo.New(s)
	theme, e := repo.Create(ctx, u.ID, "Family", nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.Exec(`UPDATE name_themes SET created_at='broken' WHERE id=?`, theme.ID); e != nil {
		t.Fatal(e)
	}
	h, e := New(Options{Repo: repo, Policy: allowPolicy{}, Resolve: func(*http.Request) (auth.Context, error) { return auth.Context{RealUser: u, EffectiveUser: u}, nil }})
	if e != nil {
		t.Fatal(e)
	}
	w := request(h, "PUT", "/api/v1/name-themes/active", `{"theme_id":"none"}`, "user")
	if w.Code != 500 {
		t.Fatal(w.Code, w.Body.String())
	}
	active, e := repo.Active(ctx, u.ID)
	if e != nil || active == nil || *active != "none" {
		t.Fatal(active, e)
	}
}
