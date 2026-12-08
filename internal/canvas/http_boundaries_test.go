package canvas

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
)

// These three cases preserve every assertion in otto-canvas/http.rs, alongside
// the real HTTP/SQLite tests below. Go request goroutines do not occupy a Tokio
// runtime worker; large-body correctness is asserted without a fake pool hook.
func TestSourceHTTPDocIsKeptAsRawTextWithoutReserialising(t *testing.T) {
	r := httptest.NewRequest("PUT", "/", nil)
	r.Header.Set("Content-Type", "application/json")
	var req UpdateSceneReq
	if e := canvasJSONBody(r, []byte(`{"doc": {"b": 1,  "a": [1, 2]}, "title": "t"}`), req.UnmarshalJSON); e != nil {
		t.Fatal(e)
	}
	if RawDoc(req.Doc) != `{"b": 1,  "a": [1, 2]}` || req.Title == nil || *req.Title != "t" {
		t.Fatal(req)
	}
}
func TestSourceHTTPNullOrMissingDocLeavesDocumentUnchanged(t *testing.T) {
	r := httptest.NewRequest("PUT", "/", nil)
	r.Header.Set("Content-Type", "application/json")
	for _, body := range []string{`{"doc":null}`, `{"title":"x"}`} {
		var req UpdateSceneReq
		if e := canvasJSONBody(r, []byte(body), req.UnmarshalJSON); e != nil || req.Doc != nil {
			t.Fatal(req, e)
		}
	}
}
func TestSourceHTTPLargeBodiesAndJSONOrTypeRejections(t *testing.T) {
	r := httptest.NewRequest("PUT", "/", nil)
	r.Header.Set("Content-Type", "application/json")
	var req UpdateSceneReq
	if e := canvasJSONBody(r, []byte(`{"doc":{"source":"`+strings.Repeat("x", 2*1024*1024)+`"}}`), req.UnmarshalJSON); e != nil || len(RawDoc(req.Doc)) <= 2*1024*1024 {
		t.Fatal(len(req.Doc), e)
	}
	requireKind(t, canvasJSONBody(r, []byte(`{"doc": {`), req.UnmarshalJSON), core.Invalid)
	r.Header.Set("Content-Type", "text/plain")
	requireKind(t, canvasJSONBody(r, []byte(`{}`), req.UnmarshalJSON), core.UnsupportedMedia)
	r.Header.Del("Content-Type")
	if e := canvasJSONBody(r, []byte(`{}`), req.UnmarshalJSON); e == nil {
		t.Fatal("missing media accepted")
	}
}

func TestHTTPSourceHeaderValueAndNamedPathRejections(t *testing.T) {
	f := canvasHTTPSetup(t)
	base := "/api/v1/workspaces/w1/canvas/scenes"
	// HeaderValue::to_str rejects non-visible ASCII; EqualFold must not
	// accidentally accept long-s as the ASCII s in application/json.
	for _, media := range []string{"application/jſon", "application/json; bad=é", "\rapplication/json"} {
		t.Run(media, func(t *testing.T) {
			canvasStatus(t, f.call(t, "editor", "POST", base, `{"title":"x"}`, "Content-Type", media), 415)
		})
	}
	for _, tc := range []struct{ path, key string }{{"/api/v1/workspaces/%FF/canvas/scenes", "ws"}, {"/api/v1/canvas/scenes/%FF", "id"}, {"/api/v1/canvas/files/%FF", "sha"}, {"/api/v1/sessions/%FF/canvas-refs", "sid"}, {"/api/v1/canvas/scenes/x/versions/%FF/restore", "vid"}, {"/api/v1/sessions/session/canvas-refs/%FF", "scene_id"}} {
		t.Run(tc.key, func(t *testing.T) {
			method := "GET"
			if tc.key == "vid" {
				method = "POST"
			}
			if tc.key == "scene_id" {
				method = "DELETE"
			}
			w := f.call(t, "editor", method, tc.path, "")
			canvasStatus(t, w, 400)
			if w.Body.String() != "Invalid URL: Invalid UTF-8 in `"+tc.key+"`" {
				t.Fatal(tc, w.Body.String())
			}
		})
	}
	data := "data:image/png;base64,cHJpdmF0ZQ=="
	s := newCanvasScene(t, f.repoFixture, imageDoc([][2]string{{"a", data}}, "x"))
	sha := scanRefs(s.DocJSON)[0]
	// An invalid byte elsewhere in If-None-Match invalidates the header value.
	t.Run("invalid_etag_header", func(t *testing.T) {
		canvasStatus(t, f.call(t, "viewer", "GET", "/api/v1/canvas/files/"+sha, "", "If-None-Match", "\xff, \""+sha+"\""), 200)
	})
}

func TestHTTPSourceSnapshotFailureSaveVersusRestore(t *testing.T) {
	f := canvasHTTPSetup(t)
	s := newCanvasScene(t, f.repoFixture, `{"v":1}`)
	old := snapshot(t, f.repoFixture, s.ID)
	p := "/api/v1/canvas/scenes/" + s.ID
	if _, e := f.store.Writer.Exec(`CREATE TRIGGER reject_canvas_history BEFORE INSERT ON canvas_scene_versions BEGIN SELECT RAISE(ABORT,'private history fixture'); END`); e != nil {
		t.Fatal(e)
	}
	// A user save's history failure is best effort; restore's history failure
	// must abort before changing the authoritative doc.
	canvasStatus(t, f.call(t, "editor", "PUT", p, `{"doc":{"v":2}}`), 200)
	w := f.call(t, "editor", "POST", p+"/versions/"+*old+"/restore", "")
	canvasStatus(t, w, 500)
	row, e := f.repo.Get(context.Background(), s.ID)
	if e != nil || row.DocJSON != `{"v":2}` {
		t.Fatal(row, e)
	}
	if _, e = f.store.Writer.Exec(`DROP TRIGGER reject_canvas_history`); e != nil {
		t.Fatal(e)
	}
	canvasStatus(t, f.call(t, "editor", "POST", p+"/versions/"+*old+"/restore", ""), 200)
}

type canvasBrokenBody struct{ reads int }

func (b *canvasBrokenBody) Read([]byte) (int, error) {
	b.reads++
	return 0, errors.New("private transport failed")
}
func (*canvasBrokenBody) Close() error { return nil }
func TestHTTPSourceBodyAdmissionAndNoBodyExtraction(t *testing.T) {
	f := canvasHTTPSetup(t)
	s := newCanvasScene(t, f.repoFixture, `{}`)
	version := snapshot(t, f.repoFixture, s.ID)
	for _, tc := range []struct {
		method, path, user string
		status, reads      int
	}{{"POST", "/api/v1/workspaces/w1/canvas/scenes", "viewer", 400, 1}, {"POST", "/api/v1/workspaces/w1/canvas/scenes", "denied", 403, 0}, {"GET", "/api/v1/canvas/scenes/" + s.ID, "editor", 200, 0}, {"POST", "/api/v1/canvas/scenes/" + s.ID + "/versions/" + *version + "/restore", "editor", 200, 0}} {
		b := &canvasBrokenBody{}
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Body = b
		r.Header.Set("Authorization", "Bearer "+f.tokens[tc.user])
		r.Header.Set("Content-Type", "text/plain")
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		canvasStatus(t, w, tc.status)
		if b.reads != tc.reads {
			t.Fatal(tc, b.reads)
		}
		if tc.reads > 0 && w.Body.String() != "Failed to buffer the request body: private transport failed" {
			t.Fatal(w.Body.String())
		}
	}
}

func TestHTTPSourceCredentialGuardAndFeatureSeparation(t *testing.T) {
	f := canvasHTTPSetup(t)
	var credentials []auth.RequestCredential
	o := f.options
	o.Policy = NewHTTPPolicy(f.store, func(r *http.Request, a auth.Context, _ string) error {
		credentials = append(credentials, auth.RequestCredentialFrom(r.Context()))
		if r.Method == "DELETE" {
			return core.Error{Kind: core.Forbidden, Detail: "fixture managed read-only guard"}
		}
		return nil
	})
	var err error
	f.h, err = NewHTTP(o)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := auth.New(f.store).IssueSessionAPIToken(context.Background(), "u1", "session")
	if err != nil {
		t.Fatal(err)
	}
	f.tokens["managed"] = token
	s := newCanvasScene(t, f.repoFixture, `{}`)
	p := "/api/v1/canvas/scenes/" + s.ID
	canvasStatus(t, f.call(t, "managed", "GET", p, ""), 200)
	canvasStatus(t, f.call(t, "managed", "PUT", p, `{"title":"managed"}`), 200)
	canvasStatus(t, f.call(t, "managed", "DELETE", p, ""), 403)
	if len(credentials) != 3 || credentials[0] != (auth.RequestCredential{Agent: true}) || credentials[1] != (auth.RequestCredential{Agent: true, RootWithheld: true}) {
		t.Fatal(credentials)
	}
	// MCP-only and share restrictions are rejected before the feature/host guard.
	before := len(credentials)
	o.Resolve = func(*http.Request) (auth.Context, error) {
		a, e := auth.New(f.store).Authenticate(context.Background(), f.tokens["editor"])
		a.MCPOnly = true
		return a, e
	}
	f.h, err = NewHTTP(o)
	if err != nil {
		t.Fatal(err)
	}
	canvasStatus(t, f.call(t, "editor", "GET", p, ""), 403)
	if len(credentials) != before {
		t.Fatal(credentials)
	}
}

func TestHTTPExactSceneCapAndDefaultReferenceCap(t *testing.T) {
	f := canvasHTTPSetup(t)
	base := "/api/v1/workspaces/w1/canvas/scenes"
	body := `{"title":"cap"}`
	canvasStatus(t, f.call(t, "editor", "POST", base, body+strings.Repeat(" ", SceneBodyLimit-len(body))), 201)
	canvasStatus(t, f.call(t, "viewer", "POST", "/api/v1/sessions/session/canvas-refs", strings.Repeat(" ", 2*1024*1024+1)), 413)
}

func TestHTTPAllSourceTemplatesMethodsHEADAndQueryOrder(t *testing.T) {
	f := canvasHTTPSetup(t)
	s := newCanvasScene(t, f.repoFixture, `{}`)
	v := snapshot(t, f.repoFixture, s.ID)
	for _, tc := range []struct {
		path, allow string
		head        bool
	}{{"/api/v1/canvas/scenes", "GET,HEAD", true}, {"/api/v1/workspaces/w1/canvas/scenes", "GET,HEAD,POST", true}, {"/api/v1/canvas/scenes/" + s.ID, "GET,HEAD,PUT,DELETE", true}, {"/api/v1/canvas/scenes/" + s.ID + "/versions", "GET,HEAD", true}, {"/api/v1/canvas/scenes/" + s.ID + "/versions/" + *v + "/restore", "POST", false}, {"/api/v1/canvas/files/" + strings.Repeat("a", 64), "GET,HEAD", true}, {"/api/v1/sessions/session/canvas-refs", "GET,HEAD,POST", true}, {"/api/v1/sessions/session/canvas-refs/" + s.ID, "DELETE", false}} {
		w := f.call(t, "editor", "PATCH", tc.path, "")
		canvasStatus(t, w, 405)
		if w.Header().Get("Allow") != tc.allow {
			t.Fatal(tc, w.Header())
		}
		if !tc.head {
			canvasStatus(t, f.call(t, "editor", "HEAD", tc.path, ""), 405)
			continue
		}
		get := f.call(t, "viewer", "GET", tc.path, "")
		head := f.call(t, "viewer", "HEAD", tc.path, "")
		if head.Code != get.Code || head.Body.Len() != 0 || head.Header().Get("Content-Length") != get.Header().Get("Content-Length") {
			t.Fatal(tc, get, head)
		}
	}
	w := f.call(t, "editor", "PUT", "/api/v1/canvas/scenes/"+s.ID+"?files=a&files=b&summary=no", `{}`)
	canvasStatus(t, w, 400)
	if !strings.Contains(w.Body.String(), "summary:") {
		t.Fatal(w.Body.String())
	}
	// Query fields belong to their extractor only; lists and deletes ignore them.
	canvasStatus(t, f.call(t, "editor", "GET", "/api/v1/canvas/scenes?files=a&files=b&summary=no", ""), 200)
	canvasStatus(t, f.call(t, "editor", "GET", "/api/v1/canvas/scenes/"+s.ID+"?files=re%66&ignored=%FF&bad=%ZZ", ""), 200)
	other := newCanvasScene(t, f.repoFixture, `{}`)
	canvasStatus(t, f.call(t, "editor", "POST", "/api/v1/canvas/scenes/"+other.ID+"/versions/"+*v+"/restore", ""), 404)
	canvasStatus(t, f.call(t, "editor", "DELETE", "/api/v1/canvas/scenes/"+other.ID+"?files=a&files=b", ""), 204)
}

func TestHTTPActualCanvasGrantIsIndependentAndViewIsReadOnly(t *testing.T) {
	f := canvasHTTPSetup(t)
	ctx := context.Background()
	grants := access.NewGrantsRepo(f.store)
	u := f.users["denied"]
	if e := grants.SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	canvasStatus(t, f.call(t, "denied", "GET", "/api/v1/sessions/session/canvas-refs", ""), 403)
	if e := grants.SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Canvas, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	canvasStatus(t, f.call(t, "denied", "GET", "/api/v1/canvas/scenes", ""), 200)
	canvasStatus(t, f.call(t, "denied", "POST", "/api/v1/workspaces/w1/canvas/scenes", `{}`), 403)
	canvasStatus(t, f.call(t, "denied", "POST", "/api/v1/sessions/session/canvas-refs", `{}`), 403)
}
