//go:build !otto_insights_plugin_only

package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/contextengine"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type insightsHostFixture struct {
	base    *notificationHostFixture
	owner   *insightsRuntime
	manager *sessionmanager.Manager
	options insightsHostOptions
	policy  authRoutePolicy
	h       http.Handler
}

func newInsightsHostFixture(t *testing.T) *insightsHostFixture {
	t.Helper()
	f := newNotificationHostFixture(t)
	home := t.TempDir()
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(f.store), f.bus, providers, sessionmanager.Options{DataDir: f.dir, Home: home, Isolated: true})
	o := insightsHostOptions{Home: home, Library: contextengine.NewLibrary(filepath.Join(f.dir, "library")), Providers: providers}
	policy := authRoutePolicy{store: f.store, grants: access.NewGrantsRepo(f.store)}
	r, e := composeInsights(context.Background(), f.store, f.tokens, policy, manager, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := r.Close(context.Background()); e != nil {
			t.Error(e)
		}
	})
	return &insightsHostFixture{f, r, manager, o, policy, dispatchInsights(http.NotFoundHandler(), r)}
}
func TestInsightsHostInertSameOwnersMarkerAndExplicitStartClose(t *testing.T) {
	f := newInsightsHostFixture(t)
	if !f.owner.service.UsesStore(f.base.store) || !f.owner.service.UsesManager(f.manager) {
		t.Fatal("duplicated owners")
	}
	if _, e := os.Stat(f.owner.service.Directory()); !os.IsNotExist(e) {
		t.Fatal("constructor created files", e)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, f.base.request("GET", "/api/v1/insights/config", ""))
	status(t, w, 200)
	if e := f.owner.Start(); e != nil {
		t.Fatal(e)
	}
	if e := f.owner.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e := f.owner.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e := f.base.store.Reader.Ping(); e != nil {
		t.Fatal("closed borrowed state", e)
	}
	if e := f.owner.Start(); e == nil {
		t.Fatal("started afterclose")
	}
	w = httptest.NewRecorder()
	f.h.ServeHTTP(w, f.base.request("HEAD", "/api/v1/insights/config", ""))
	status(t, w, 503)
	if w.Body.Len() != 0 {
		t.Fatal("lateHEAD body")
	}
	if e := os.WriteFile(filepath.Join(f.base.dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	if r, e := composeInsights(context.Background(), f.base.store, f.base.tokens, f.policy, f.manager, f.base.bus, f.options); e == nil {
		r.Close(context.Background())
		t.Fatal("adopted inert copy")
	}
}
func TestInsightsHostActualCredentialOrderAndPathExtractor(t *testing.T) {
	f := newInsightsHostFixture(t)
	a, e := f.base.tokens.Authenticate(context.Background(), f.base.token)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(f.base.store).Create(context.Background(), "private", t.TempDir(), a.EffectiveUser.ID)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.base.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "private-unlaunched", Title: "private", CWD: ws.RootPath, CreatedBy: a.EffectiveUser.ID, Meta: []byte(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := f.base.tokens.IssueSessionAPIToken(context.Background(), a.EffectiveUser.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	mcp, e := f.base.tokens.IssueMCPToken(context.Background(), a.EffectiveUser.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct{ method, path, token, want string }{{"PUT", "/api/v1/insights/config", managed, "cannot administer Otto"}, {"POST", "/api/v1/insights/run", managed, "read-only"}, {"GET", "/api/v1/insights/config", mcp, "mcp-restricted"}} {
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader("{invalid"))
		r.Header.Set("Authorization", "Bearer "+tc.token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		if w.Code != 403 || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, f.base.request("POST", "/api/v1/insights/runs/%FF/cancel", ""))
	status(t, w, 400)
}
func TestInsightsHostCloseInterruptsAndJoinsOriginalBody(t *testing.T) {
	f := newInsightsHostFixture(t)
	body := &automationBlockedBody{entered: make(chan struct{}), closed: make(chan struct{}), release: make(chan struct{}), readDone: make(chan struct{})}
	r := httptest.NewRequest("PUT", "/api/v1/insights/config", body)
	r.Header.Set("Authorization", "Bearer "+f.base.token)
	r.Header.Set("Content-Type", "application/json")
	handled := make(chan struct{})
	go func() { defer close(handled); f.h.ServeHTTP(httptest.NewRecorder(), r) }()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		close(body.release)
		t.Fatal("body not read")
	}
	closed := make(chan error, 1)
	go func() { closed <- f.owner.Close(context.Background()) }()
	select {
	case <-body.closed:
	case <-time.After(time.Second):
		close(body.release)
		t.Fatal("original body not closed")
	}
	select {
	case <-closed:
		close(body.release)
		t.Fatal("didn't join original Close callback")
	default:
	}
	close(body.release)
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("Close didn't join")
	}
	<-handled
	late := &automationUntouchedBody{}
	r = httptest.NewRequest("PUT", "/api/v1/insights/config", late)
	f.h.ServeHTTP(httptest.NewRecorder(), r)
	if late.reads != 0 || late.closes != 0 {
		t.Fatal("late rejected body owned")
	}
}
func TestInsightsHostCloseInterruptsOriginalWriter(t *testing.T) {
	f := newInsightsHostFixture(t)
	writer := &reviewProofBlockedWriter{header: make(http.Header), entered: make(chan struct{}), release: make(chan struct{})}
	handled := make(chan struct{})
	go func() {
		defer close(handled)
		f.h.ServeHTTP(writer, f.base.request("GET", "/api/v1/insights/config", ""))
	}()
	defer func() { writer.SetWriteDeadline(time.Now()); <-handled }()
	select {
	case <-writer.entered:
	case <-time.After(time.Second):
		t.Fatal("writer not entered")
	}
	closed := make(chan error, 1)
	go func() { closed <- f.owner.Close(context.Background()) }()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("writer close failed")
	}
	select {
	case <-handled:
	default:
		t.Fatal("handler outlived Close")
	}
}
