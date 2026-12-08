package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type designHallHostFixture struct {
	*notificationHostFixture
	policy    authRoutePolicy
	workspace string
}

func newDesignHallHostFixture(t *testing.T) *designHallHostFixture {
	t.Helper()
	base := newNotificationHostFixture(t)
	a, e := base.tokens.Authenticate(context.Background(), base.token)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(base.store).Create(context.Background(), "Private Design", t.TempDir(), a.EffectiveUser.ID)
	if e != nil {
		t.Fatal(e)
	}
	return &designHallHostFixture{base, authRoutePolicy{store: base.store, grants: access.NewGrantsRepo(base.store)}, ws.ID}
}
func (f *designHallHostFixture) compose(t *testing.T, parent context.Context) *designHallRuntime {
	t.Helper()
	r, e := composeDesignHall(parent, f.store, f.tokens, f.policy, f.bus)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := r.Close(); e != nil {
			t.Error(e)
		}
	})
	return r
}
func (f *designHallHostFixture) create(t *testing.T, r *designHallRuntime) string {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"workspace_id": f.workspace, "format": "html", "title": "Actual", "content": "<h1>Owned</h1>"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, f.request("POST", "/api/v1/design/artifacts", string(b)))
	status(t, w, 201)
	var v designhall.SaveResult
	if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
		t.Fatal(e)
	}
	return v.Artifact.ID
}
func TestDesignHallHostActualServiceAuthOwnedStorageAndBus(t *testing.T) {
	f := newDesignHallHostFixture(t)
	r := f.compose(t, context.Background())
	if r.service.Store().Pool() != f.store || r.service.Bus() != f.bus || r.service.DataDir() != f.dir {
		t.Fatal("host did not borrow actual dependencies/owned profile")
	}
	h := dispatchDesignHall(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)
	status(t, call(t, h, "GET", "/api/v1/design/projects", "", "", nil), 401)
	fallback := call(t, h, "GET", "/api/v1/design/admin/import", "", f.token, nil)
	status(t, fallback, 405)
	if fallback.Header().Get("Allow") != "POST" {
		t.Fatal(fallback.Header())
	}
	status(t, call(t, h, "GET", "/api/v1/design/projects", "", f.token, nil), 200)
	sub := f.bus.Subscribe()
	defer sub.Close()
	id := f.create(t, r)
	stored, e := r.service.Store().RequireArtifact(context.Background(), id)
	if e != nil || stored.WorkspaceID != f.workspace {
		t.Fatal(stored, e)
	}
	w := call(t, h, "GET", "/api/v1/design/artifacts/"+id+"/content", "", f.token, nil)
	status(t, w, 200)
	if w.Body.String() != "<h1>Owned</h1>" {
		t.Fatal(w.Body.String())
	}
	if path := r.service.WorkFile(stored); path == nil || !strings.HasPrefix(*path, filepath.Join(f.dir, "design")+string(os.PathSeparator)) {
		t.Fatal("working copy escaped owned profile", path)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for {
		ev, e := sub.Recv(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if v, ok := ev.(events.DesignArtifactUpdated); ok && v.ArtifactID == id {
			break
		}
	}
	bad, _ := json.Marshal(map[string]string{"workspace_id": f.workspace, "format": "scene3d", "title": "Invalid", "content": "{}"})
	status(t, call(t, h, "POST", "/api/v1/design/artifacts", string(bad), f.token, nil), 400)
	if e = r.Close(); e != nil {
		t.Fatal(e)
	}
	if e = f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed store closed", e)
	}
	if _, e = f.bus.Publish(events.DesignArtifactUpdated{WorkspaceID: f.workspace, ArtifactID: id, Change: "private-owned-proof"}); e != nil {
		t.Fatal("borrowed bus closed", e)
	}
}
func TestDesignHallHostMarkerAndRequiredDependenciesBeforeActivation(t *testing.T) {
	f := newDesignHallHostFixture(t)
	if e := os.WriteFile(filepath.Join(f.dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private validation marker"), 0600); e != nil {
		t.Fatal(e)
	}
	var before int
	if e := f.store.Reader.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name='design_search_fts'`).Scan(&before); e != nil {
		t.Fatal(e)
	}
	if r, e := composeDesignHall(context.Background(), f.store, f.tokens, f.policy, f.bus); r != nil || e == nil || !strings.Contains(e.Error(), "validation-only") {
		t.Fatal(r, e)
	}
	if _, e := os.Stat(filepath.Join(f.dir, "design")); !os.IsNotExist(e) {
		t.Fatal("marker activated Design storage", e)
	}
	var after int
	_ = f.store.Reader.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name='design_search_fts'`).Scan(&after)
	if after != before {
		t.Fatal("marker activated FTS", before, after)
	}
	if r, e := composeDesignHall(nil, f.store, f.tokens, f.policy, f.bus); r != nil || e == nil {
		t.Fatal("missing lifetime", r, e)
	}
	if r, e := composeDesignHall(context.Background(), f.store, f.tokens, authRoutePolicy{}, f.bus); r != nil || e == nil {
		t.Fatal("missing actual policy", r, e)
	}
}
func designHallBodyRequest(f *designHallHostFixture, b *notificationHostJoinBody) *http.Request {
	r := f.request("POST", "/api/v1/design/artifacts", "")
	r.Header.Set("Content-Type", "application/json")
	r.Body = b
	return r
}
func TestDesignHallHostCancelCloseInterruptAndJoinOriginalBody(t *testing.T) {
	for _, callerCancel := range []bool{false, true} {
		t.Run(map[bool]string{false: "host close", true: "caller cancel"}[callerCancel], func(t *testing.T) {
			f := newDesignHallHostFixture(t)
			r := f.compose(t, context.Background())
			deadline := &atomic.Bool{}
			body := &notificationHostJoinBody{notificationHostBody: newNotificationHostBody(), started: make(chan struct{}), mayReturn: make(chan struct{}), deadline: deadline}
			defer body.notificationHostBody.Close()
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(body.mayReturn) }) }
			defer release()
			var replacementClosed atomic.Bool
			actual := r.handler
			r.handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				req.Body = notificationWrappedBody{req.Body, &replacementClosed}
				actual.ServeHTTP(w, req)
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req := designHallBodyRequest(f, body).WithContext(ctx)
			w := &notificationHostWriter{ResponseRecorder: httptest.NewRecorder(), deadline: deadline, wrote: make(chan struct{})}
			handled := make(chan struct{})
			go func() { defer close(handled); r.ServeHTTP(w, req) }()
			select {
			case <-body.entered:
			case <-time.After(2 * time.Second):
				t.Fatal("body not admitted")
			}
			closed := make(chan error, 1)
			if callerCancel {
				cancel()
			} else {
				go func() { closed <- r.Close() }()
			}
			select {
			case <-body.started:
			case <-time.After(2 * time.Second):
				t.Fatal("original body not canceled")
			}
			if callerCancel {
				go func() { closed <- r.Close() }()
			}
			select {
			case <-w.wrote:
			case <-time.After(2 * time.Second):
				t.Fatal("interrupted extraction did not unwind")
			}
			if body.beforeDeadline.Load() || replacementClosed.Load() {
				t.Fatal("wrong transport/body cancellation order")
			}
			select {
			case e := <-closed:
				t.Fatal("Close did not join body callback", e)
			case <-time.After(30 * time.Millisecond):
			}
			release()
			select {
			case e := <-closed:
				if e != nil {
					t.Fatal(e)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("Close failed to join")
			}
			select {
			case <-handled:
			case <-time.After(2 * time.Second):
				t.Fatal("request failed to return")
			}
			fresh := newNotificationHostBody()
			defer fresh.Close()
			refused := f.request("POST", "/api/v1/design/artifacts", "")
			refused.Body = fresh
			out := httptest.NewRecorder()
			r.ServeHTTP(out, refused)
			status(t, out, 503)
			untouchedNotificationHostBody(t, fresh)
			if e := f.store.Reader.PingContext(context.Background()); e != nil {
				t.Fatal("borrowed store closed", e)
			}
		})
	}
}

func TestDesignHallHostActualManagedReadOnlyRootAndHumanApproval(t *testing.T) {
	f := newDesignHallHostFixture(t)
	r := f.compose(t, context.Background())
	id := f.create(t, r)
	a, e := f.tokens.Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	saved, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.workspace, Kind: sessionmodel.Agent, Provider: "private-unlaunched", Title: "Private read-only session", CWD: t.TempDir(), CreatedBy: a.EffectiveUser.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	token, _, e := f.tokens.IssueSessionAPIToken(context.Background(), a.EffectiveUser.ID, saved.ID)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/design/artifacts/" + id
	status(t, call(t, r, "PATCH", path, `{"title":"denied"}`, token, nil), 403)
	status(t, call(t, r, "GET", path, "", token, nil), 200)
	status(t, call(t, r, "HEAD", path, "", token, nil), 200)
	if _, e = f.store.Writer.Exec(`UPDATE sessions SET meta_json='{}' WHERE id=?`, saved.ID); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, r, "PATCH", path, `{"title":"source writable root"}`, token, nil), 200)
	// Source explicitly keeps raw IsRoot here. Approval remains a human route.
	status(t, call(t, r, "GET", "/api/v1/design/admin/storage", "", token, nil), 200)
	status(t, call(t, r, "POST", path+"/approve", `{}`, token, nil), 403)
	status(t, call(t, r, "POST", path+"/approve", `{}`, f.token, nil), 200)
	if _, e = f.store.Writer.Exec(`UPDATE sessions SET meta_json='{"read_only":true}' WHERE id=?`, saved.ID); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, r, "POST", "/api/v1/design/admin/prune", `{}`, token, nil), 403)
}
