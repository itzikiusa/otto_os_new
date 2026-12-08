package canvas

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"strings"
	"testing"
)

type canvasHTTPFixture struct {
	*repoFixture
	h       http.Handler
	users   map[string]identity.User
	tokens  map[string]string
	bus     *events.Bus
	options HTTPOptions
}

func canvasHTTPSetup(t *testing.T) *canvasHTTPFixture {
	t.Helper()
	f := &canvasHTTPFixture{repoFixture: canvasRepoFixture(t), users: map[string]identity.User{}, tokens: map[string]string{}}
	ctx := context.Background()
	var err error
	f.users["editor"], err = identity.New(f.store).Get(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"viewer", "outsider", "denied", "root"} {
		u, e := identity.New(f.store).Create(ctx, name, "fixture", name, name == "root")
		if e != nil {
			t.Fatal(e)
		}
		f.users[name] = u
	}
	for name, u := range f.users {
		if name != "denied" {
			if e := access.NewGrantsRepo(f.store).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Canvas, Capability: access.Edit}}); e != nil {
				t.Fatal(e)
			}
		}
		token, _, e := auth.New(f.store).IssueAPIToken(ctx, u.ID, nil)
		if e != nil {
			t.Fatal(e)
		}
		f.tokens[name] = token
	}
	for name, role := range map[string]string{"editor": "editor", "viewer": "viewer"} {
		if _, e := f.store.Writer.ExecContext(ctx, `INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('w1',?,?)`, f.users[name].ID, role); e != nil {
			t.Fatal(e)
		}
	}
	f.bus, err = events.NewBus(32)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.bus.Close)
	home := t.TempDir()
	manager := sessionmanager.New(sessionsrepo.New(f.store), f.bus, meta.NewRegistry(nil, meta.Host{LookupEnv: func(k string) (string, bool) { return home, k == "HOME" }}), sessionmanager.Options{Home: home, DataDir: t.TempDir(), Isolated: true})
	t.Cleanup(func() {
		if _, e := manager.ShutdownAll(ctx); e != nil {
			t.Error(e)
		}
	})
	f.options = HTTPOptions{Repo: f.repo, Manager: manager, Events: f.bus, Resolve: func(r *http.Request) (auth.Context, error) {
		return auth.New(f.store).Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Policy: NewHTTPPolicy(f.store, func(*http.Request, auth.Context, string) error { return nil })}
	f.h, err = NewHTTP(f.options)
	if err != nil {
		t.Fatal(err)
	}
	return f
}
func (f *canvasHTTPFixture) call(t *testing.T, user, method, path, body string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+f.tokens[user])
	r.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func canvasStatus(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d wanted %d: %s", w.Code, status, w.Body.String())
	}
}
func httpScene(t *testing.T, w *httptest.ResponseRecorder, status int) Scene {
	t.Helper()
	canvasStatus(t, w, status)
	var s Scene
	if e := json.Unmarshal(w.Body.Bytes(), &s); e != nil {
		t.Fatal(e)
	}
	return s
}

func TestHTTPRealCRUDRawDocHistoryAndBodylessRestore(t *testing.T) {
	f := canvasHTTPSetup(t)
	base := "/api/v1/workspaces/w1/canvas/scenes"
	raw := `{"b": 1,  "a": [1, 2]}`
	s := httpScene(t, f.call(t, "editor", "POST", base, `{"title":"one","doc":`+raw+`}`), 201)
	if s.DocJSON != raw || s.Provider != "claude" || s.CreatedBy != "u1" {
		t.Fatal(s)
	}
	p := "/api/v1/canvas/scenes/" + s.ID
	var list []SceneSummary
	w := f.call(t, "editor", "GET", "/api/v1/canvas/scenes", "")
	canvasStatus(t, w, 200)
	if e := json.Unmarshal(w.Body.Bytes(), &list); e != nil || len(list) != 1 {
		t.Fatal(list, e)
	}
	canvasStatus(t, f.call(t, "viewer", "GET", p, ""), 200)
	canvasStatus(t, f.call(t, "viewer", "PUT", p, `{"title":"forbidden"}`), 403)
	w = f.call(t, "editor", "PUT", p+"?summary=true", `{"doc":{"v":2},"title":"two"}`)
	canvasStatus(t, w, 200)
	if strings.Contains(w.Body.String(), "doc_json") {
		t.Fatal(w.Body.String())
	}
	v := versions(t, f.repoFixture, s.ID)
	if len(v) != 1 || v[0].Origin != "user" {
		t.Fatal(v)
	}
	canvasStatus(t, f.call(t, "editor", "PUT", p, `{"doc":null,"provider":"","title":"three"}`), 200)
	current := httpScene(t, f.call(t, "editor", "GET", p, ""), 200)
	if current.DocJSON != `{"v":2}` || current.Provider != "" {
		t.Fatal(current)
	}
	restored := httpScene(t, f.call(t, "editor", "POST", p+"/versions/"+v[0].ID+"/restore", "NOT JSON", "Content-Type", "text/plain"), 200)
	if restored.DocJSON != raw {
		t.Fatal(restored.DocJSON)
	}
	v = versions(t, f.repoFixture, s.ID)
	if len(v) != 2 || v[0].Origin != "restore" {
		t.Fatal(v)
	}
	canvasStatus(t, f.call(t, "editor", "GET", p+"/versions", ""), 200)
	head := f.call(t, "viewer", "HEAD", p, "")
	canvasStatus(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Fatal(head)
	}
	canvasStatus(t, f.call(t, "editor", "POST", p+"/versions/missing/restore", ""), 404)
	canvasStatus(t, f.call(t, "editor", "DELETE", p, "bad ignored body"), 204)
	canvasStatus(t, f.call(t, "editor", "GET", p, ""), 404)
}

func TestHTTPSourceExtractionOrderAndMedia(t *testing.T) {
	f := canvasHTTPSetup(t)
	base := "/api/v1/workspaces/w1/canvas/scenes"
	for _, tc := range []struct {
		user, body, media string
		status            int
		part              string
	}{{"viewer", "{", "text/plain", 403, "requires at least editor"}, {"editor", "{", "application/json", 400, "invalid JSON body:"}, {"editor", `{"title":1}`, "application/json", 400, "expected a string"}, {"editor", `{"title":"x","title":"y"}`, "application/json", 400, "duplicate field"}, {"editor", `{"title":"x"}`, "text/plain", 415, "expected application/json"}, {"editor", `{"title":"x"}`, "Application/thing+json", 415, "expected application/json"}, {"editor", `{"title":"x"}`, "APPLICATION/JSON; charset=UTF-8", 201, ""}, {"editor", `{"title":"x"}`, "application/thing+json; garbage", 201, ""}, {"denied", `{`, "application/json", 403, "requires canvas:edit"}, {"", `{`, "application/json", 401, "unauthorized"}} {
		w := f.call(t, tc.user, "POST", base, tc.body, "Content-Type", tc.media)
		canvasStatus(t, w, tc.status)
		if !strings.Contains(w.Body.String(), tc.part) {
			t.Fatal(tc, w.Body.String())
		}
	}
	big := `{"title":"big","doc":{"source":"` + strings.Repeat("x", 2*1024*1024) + `"}}`
	canvasStatus(t, f.call(t, "editor", "POST", base, big), 201)
	canvasStatus(t, f.call(t, "viewer", "POST", base, strings.Repeat("x", 25*1024*1024+1)), 413)
	// Ref Json extraction precedes handler role checks, unlike custom scene decoding.
	canvasStatus(t, f.call(t, "viewer", "POST", "/api/v1/sessions/session/canvas-refs", `{"scene_id":1}`), 422)
	canvasStatus(t, f.call(t, "viewer", "POST", "/api/v1/sessions/session/canvas-refs", `{"scene_id":"x"}`), 403)
}

func TestHTTPRealRefsEventsAndWorkspaceIsolation(t *testing.T) {
	f := canvasHTTPSetup(t)
	s := newCanvasScene(t, f.repoFixture, `{}`)
	p := "/api/v1/sessions/session/canvas-refs"
	sub := f.bus.Subscribe()
	defer sub.Close()
	empty := f.call(t, "viewer", "GET", p, "")
	canvasStatus(t, empty, 200)
	if empty.Body.String() != "[]" {
		t.Fatal(empty.Body.String())
	}
	canvasStatus(t, f.call(t, "viewer", "DELETE", p+"/"+s.ID, ""), 403)
	for i := 0; i < 2; i++ {
		canvasStatus(t, f.call(t, "editor", "POST", p, `{"scene_id":"`+s.ID+`"}`), 204)
		event, e := sub.TryRecv()
		v, ok := event.(events.CanvasRefsChanged)
		if e != nil || !ok || v.WorkspaceID != "w1" || v.SessionID != "session" {
			t.Fatal(event, e)
		}
	}
	w := f.call(t, "viewer", "GET", p, "")
	canvasStatus(t, w, 200)
	var refs []SceneSummary
	_ = json.Unmarshal(w.Body.Bytes(), &refs)
	if len(refs) != 1 || refs[0].ID != s.ID {
		t.Fatal(refs)
	}
	for i := 0; i < 2; i++ {
		canvasStatus(t, f.call(t, "editor", "DELETE", p+"/"+s.ID, ""), 204)
		if _, e := sub.TryRecv(); e != nil {
			t.Fatal(e)
		}
	}
	empty = f.call(t, "viewer", "GET", p, "")
	canvasStatus(t, empty, 200)
	if empty.Body.String() != "[]" {
		t.Fatal(empty.Body.String())
	}
	if row, e := f.repo.Get(context.Background(), s.ID); row == nil || e != nil {
		t.Fatal(row, e)
	}
	canvasStatus(t, f.call(t, "outsider", "GET", p, ""), 403)
	canvasStatus(t, f.call(t, "editor", "GET", "/api/v1/sessions/missing/canvas-refs", ""), 404)
	if _, e := f.store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) SELECT 'w2','second',root_path,created_at FROM workspaces WHERE id='w1'`); e != nil {
		t.Fatal(e)
	}
	other, e := f.repo.Create(context.Background(), NewScene{WorkspaceID: "w2", CreatedBy: "u1", Title: "cross", Provider: "claude", DocJSON: `{}`})
	if e != nil {
		t.Fatal(e)
	}
	w = f.call(t, "editor", "POST", p, `{"scene_id":"`+other.ID+`"}`)
	canvasStatus(t, w, 404)
	if !strings.Contains(w.Body.String(), "not in this session's workspace") {
		t.Fatal(w.Body.String())
	}
	empty = f.call(t, "editor", "GET", p, "")
	canvasStatus(t, empty, 200)
	if empty.Body.String() != "[]" {
		t.Fatal(empty.Body.String())
	}
	// Global creator list deliberately has no workspace-role gate.
	w = f.call(t, "editor", "GET", "/api/v1/canvas/scenes", "")
	canvasStatus(t, w, 200)
	_ = json.Unmarshal(w.Body.Bytes(), &refs)
	if len(refs) != 2 {
		t.Fatal(refs)
	}
}

func TestHTTPImagesRefsCachingAndHiddenExistence(t *testing.T) {
	f := canvasHTTPSetup(t)
	data := "data:image/png;base64," + strings.Repeat("Q", 3*1024*1024)
	s := newCanvasScene(t, f.repoFixture, imageDoc([][2]string{{"image", data}}, "test"))
	refs := scanRefs(s.DocJSON)
	if len(refs) != 1 {
		t.Fatal(s)
	}
	p := "/api/v1/canvas/files/" + refs[0]
	w := f.call(t, "viewer", "GET", p, "")
	canvasStatus(t, w, 200)
	if w.Body.String() != data || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Header().Get("Cache-Control") != "private, max-age=31536000, immutable" {
		t.Fatal(w)
	}
	etag := w.Header().Get("ETag")
	w = f.call(t, "viewer", "GET", p, "", "If-None-Match", `"other", `+etag)
	canvasStatus(t, w, 304)
	if w.Body.Len() != 0 || w.Header().Get("ETag") != etag {
		t.Fatal(w)
	}
	canvasStatus(t, f.call(t, "outsider", "GET", p, "", "If-None-Match", etag), 404)
	canvasStatus(t, f.call(t, "viewer", "GET", p, "", "If-None-Match", "W/"+etag), 200)
	canvasStatus(t, f.call(t, "viewer", "GET", "/api/v1/canvas/files/not-a-sha", ""), 400)
	stored := httpScene(t, f.call(t, "viewer", "GET", "/api/v1/canvas/scenes/"+s.ID+"?files=ref", ""), 200)
	if stored.DocJSON != s.DocJSON {
		t.Fatal(stored)
	}
	if len(stored.DocJSON) >= 10_000 {
		t.Fatal("refs-only read loaded image", len(stored.DocJSON))
	}
	portable := httpScene(t, f.call(t, "viewer", "GET", "/api/v1/canvas/scenes/"+s.ID, ""), 200)
	if len(portable.DocJSON) <= 3*1024*1024 || !strings.Contains(portable.DocJSON, data) {
		t.Fatal(portable)
	}
	refDoc := imageDoc([][2]string{{"image", FileRefPrefix + refs[0]}}, "autosave")
	request := `{"doc":` + refDoc + `}`
	if len(request) >= 200*1024 {
		t.Fatal(len(request))
	}
	canvasStatus(t, f.call(t, "editor", "PUT", "/api/v1/canvas/scenes/"+s.ID+"?summary=true", request), 200)
	w = f.call(t, "viewer", "GET", "/api/v1/canvas/scenes/"+s.ID, "")
	canvasStatus(t, w, 200)
	if !strings.Contains(w.Body.String(), "QQQQQQQQ") {
		t.Fatal("autosave lost image")
	}
	canvasStatus(t, f.call(t, "viewer", "GET", "/api/v1/canvas/files/"+strings.ToUpper(refs[0]), ""), 404)
}

func TestHTTPStrictRoutesQueryAndRequiredDependencies(t *testing.T) {
	f := canvasHTTPSetup(t)
	for _, tc := range []struct {
		method, path, allow string
		status              int
	}{{"GET", "/api/v1/canvas/scenes/", "", 404}, {"POST", "/api/v1/canvas/scenes", "GET,HEAD", 405}, {"PATCH", "/api/v1/canvas/scenes/x", "GET,HEAD,PUT,DELETE", 405}, {"POST", "/api/v1/canvas/scenes/x/assist", "", 404}, {"POST", "/api/v1/workspaces/w1/canvas/assist-preview", "", 404}} {
		w := f.call(t, "editor", tc.method, tc.path, `{}`)
		canvasStatus(t, w, tc.status)
		if w.Header().Get("Allow") != tc.allow {
			t.Fatal(w.Header())
		}
	}
	s := newCanvasScene(t, f.repoFixture, `{}`)
	p := "/api/v1/canvas/scenes/" + s.ID
	for _, q := range []string{"summary=1", "summary=true&summary=false", "files=ref&files=inline"} {
		method := "PUT"
		w := f.call(t, "editor", method, p+"?"+q, `{}`)
		canvasStatus(t, w, 400)
		if !strings.Contains(w.Body.String(), "Failed to deserialize query string:") {
			t.Fatal(w.Body.String())
		}
	}
	for i := 0; i < 5; i++ {
		o := f.options
		switch i {
		case 0:
			o.Repo = nil
		case 1:
			o.Manager = nil
		case 2:
			o.Events = nil
		case 3:
			o.Resolve = nil
		case 4:
			o.Policy = nil
		}
		if h, e := NewHTTP(o); h != nil || e == nil {
			t.Fatal(i, h, e)
		}
	}
}
