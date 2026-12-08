package daemon

import (
	"context"
	"net/http/httptest"
	"otto/internal/access"
	"strings"
	"testing"
	"time"
)

func TestIntegratedBrowserFullSourceRoutesAndSharedSettings(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	if f.app.browser.full == nil || f.app.browser.full.manager != f.app.sessions || !f.app.browser.full.turns.UsesManager(f.app.sessions) || f.app.browser.full.vault != f.app.vault || f.app.browser.full.owner.IfStarted() != nil {
		t.Fatal("full Browser must borrow exact actual authorities and stay lazy")
	}
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/v1/browser/live/status"}, {"PUT", "/api/v1/browser/live/settings"}, {"POST", "/api/v1/browser/live/install"},
		{"GET", "/api/v1/workspaces/" + ws + "/browser/live"}, {"GET", "/api/v1/browser/tabs/missing/live"}, {"POST", "/api/v1/browser/tabs/missing/live"}, {"DELETE", "/api/v1/browser/tabs/missing/live"},
		{"POST", "/api/v1/browser/tabs/missing/live/nav"}, {"POST", "/api/v1/browser/tabs/missing/live/control"}, {"POST", "/api/v1/browser/tabs/missing/live/screenshot"},
		{"POST", "/api/v1/workspaces/" + ws + "/browser/annotations/missing/send"}, {"POST", "/api/v1/workspaces/" + ws + "/browser/ask"}, {"POST", "/api/v1/workspaces/" + ws + "/browser/summarize"}, {"POST", "/api/v1/workspaces/" + ws + "/browser/vault-save"}, {"POST", "/api/v1/workspaces/" + ws + "/browser/login"}, {"POST", "/api/v1/browser/proxy-ticket"},
	} {
		status(t, call(t, f.app.handler, tc.method, tc.path, "{", "", nil), 401)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/browser/live/status", "", token, nil), 200)
	status(t, call(t, f.app.handler, "PUT", "/api/v1/browser/live/settings", `{"max_sessions":8}`, token, nil), 200)
	w := call(t, f.app.handler, "GET", "/api/v1/browser/live/status", "", token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"max_sessions":8`) {
		t.Fatal(w.Body.String())
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/"+ws+"/browser/live", "", token, nil), 200)
	// Source install reads Bytes then serde_json::from_slice and maps errors
	// to Invalid400, unlike the settings route's Json422 extractor.
	status(t, call(t, f.app.handler, "POST", "/api/v1/browser/live/install", `{"build":"not-a-build"}`, token, nil), 400)
	status(t, call(t, f.app.handler, "BREW", "/api/v1/browser/live/status", "{", "", nil), 401)
	status(t, call(t, f.app.handler, "BREW", "/api/v1/browser/live/status", "{", token, nil), 405)
	status(t, call(t, f.app.handler, "GET", "/browser/proxy", "", "", nil), 400)
	status(t, call(t, f.app.handler, "GET", "/ws/browser/missing/live", "", "", nil), 400)
}

func TestIntegratedBrowserFullScratchAndFeatureOrder(t *testing.T) {
	t.Parallel()
	f, token, _ := workbenchActualFixture(t)
	u, limited := seedAccount(t, f, "browser-limited", false)
	for _, id := range []string{"scratch", "%73cratch"} {
		status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+id+"/browser/summarize", "{", limited, nil), 404)
		status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/"+id+"/browser/live", "", token, nil), 404)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/browser/live/status", "", limited, nil), 403)
	if e := f.app.grants.SetGrants(context.Background(), u.ID, []access.Grant{{Feature: access.Browser, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/browser/live/status", "", limited, nil), 200)
	status(t, call(t, f.app.handler, "PUT", "/api/v1/browser/live/settings", "{", limited, nil), 403)
}

func TestIntegratedBrowserFullCloseJoinsBodyAndKeepsBorrowedStore(t *testing.T) {
	t.Parallel()
	f, token, _ := workbenchActualFixture(t)
	body := newUsageStalledBody()
	defer body.Close()
	r := httptest.NewRequest("PUT", "/api/v1/browser/live/settings", nil)
	r.Host = "localhost"
	r.RemoteAddr = "127.0.0.1:1234"
	r.Body = body
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	done := make(chan struct{})
	go func() { defer close(done); f.app.handler.ServeHTTP(httptest.NewRecorder(), r) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("body never admitted")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		body.Close()
		<-closed
		t.Fatal("browser body not joined")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("request outlived Close")
	}
	if e := f.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed store closed", e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/browser/live/status", "", token, nil), 503)
}
