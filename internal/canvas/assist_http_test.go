package canvas

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestActualAssistHTTPExtractionStopAndNoPlaceholderRoutes(t *testing.T) {
	f, service, _ := canvasAssistFixture(t)
	options := f.options
	options.Assist = service
	var e error
	f.h, e = NewHTTP(options)
	if e != nil {
		t.Fatal(e)
	}
	s := newCanvasScene(t, f.repoFixture, `{"format":"d2","source":"base"}`)
	p := "/api/v1/canvas/scenes/" + s.ID + "/assist"
	for _, tc := range []struct {
		user, method, path, body string
		status                   int
	}{{"viewer", "POST", p, `{"prompt":1}`, 422}, {"viewer", "POST", p, `{"prompt":"x"}`, 403}, {"editor", "POST", p, `{"prompt":"x","mode":1}`, 422}, {"editor", "POST", p, `{"prompt":"x","workspace_id":1}`, 422}, {"editor", "POST", p, `{"prompt":"x","prompt":"y"}`, 422}, {"editor", "POST", p, `{`, 400}, {"editor", "POST", p, strings.Repeat(" ", 2*1024*1024+1), 413}, {"editor", "HEAD", p, "", 405}, {"editor", "POST", "/api/v1/canvas/assist/preview", `{"prompt":"x"}`, 400}, {"outsider", "POST", "/api/v1/canvas/assist/preview", `{"prompt":"x","workspace_id":"w1"}`, 403}} {
		w := f.call(t, tc.user, tc.method, tc.path, tc.body)
		canvasStatus(t, w, tc.status)
	}
	w := f.call(t, "editor", "POST", p+"/stop", "NOT JSON", "Content-Type", "text/plain")
	canvasStatus(t, w, 200)
	if w.Body.String() != `{"stopping":false}` {
		t.Fatal(w.Body.String())
	}
	claim := canvasSceneSlots.Claim(s.ID)
	defer claim.Close()
	w = f.call(t, "editor", "POST", p+"/stop", "")
	canvasStatus(t, w, 200)
	if w.Body.String() != `{"stopping":true}` || !claim.Stopped() {
		t.Fatal(w.Body.String())
	}
	b := &canvasBrokenBody{}
	r := httptest.NewRequest("POST", p+"/stop", nil)
	r.Body = b
	r.Header.Set("Authorization", "Bearer "+f.tokens["editor"])
	out := httptest.NewRecorder()
	f.h.ServeHTTP(out, r)
	canvasStatus(t, out, 200)
	if b.reads != 0 {
		t.Fatal("Stop invented a body extractor")
	}
	options.Assist = nil
	f.h, e = NewHTTP(options)
	if e != nil {
		t.Fatal(e)
	}
	for _, path := range []string{p, p + "/stop", "/api/v1/canvas/assist/preview"} {
		canvasStatus(t, f.call(t, "editor", "POST", path, `{}`), 404)
	}
	options.Assist = &Assist{}
	if h, e := NewHTTP(options); h != nil || e == nil {
		t.Fatal("unconstructed assist accepted", h, e)
	}
}

func TestAssistHTTPBusyCannotRewriteRunningDraft(t *testing.T) {
	f, service, o := canvasAssistFixture(t)
	options := f.options
	options.Assist = service
	var e error
	f.h, e = NewHTTP(options)
	if e != nil {
		t.Fatal(e)
	}
	s := newCanvasScene(t, f.repoFixture, `{"format":"d2","source":"base"}`)
	dir := filepath.Join(o.DataDir, "canvas", s.ID)
	if e = os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(dir, "canvas.d2")
	if e = os.WriteFile(path, []byte("active private draft"), 0600); e != nil {
		t.Fatal(e)
	}
	claim := canvasSceneSlots.Claim(s.ID)
	defer claim.Close()
	w := f.call(t, "editor", "POST", "/api/v1/canvas/scenes/"+s.ID+"/assist", `{"prompt":"next","mode":null,"workspace_id":null}`)
	canvasStatus(t, w, 409)
	raw, e := os.ReadFile(path)
	if e != nil || string(raw) != "active private draft" {
		t.Fatal(string(raw), e)
	}
}
