package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func projectsHostFixture(t *testing.T) (*notificationHostFixture, *sessionmanager.Manager, authRoutePolicy, string) {
	t.Helper()
	f := newNotificationHostFixture(t)
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(f.store), f.bus, providers, sessionmanager.Options{DataDir: f.dir, Home: t.TempDir(), Isolated: true})
	a, e := f.tokens.Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(f.store).Create(context.Background(), "private projects", t.TempDir(), a.EffectiveUser.ID)
	if e != nil {
		t.Fatal(e)
	}
	return f, manager, authRoutePolicy{store: f.store, grants: access.NewGrantsRepo(f.store)}, ws.ID
}
func TestProjectsHostActualOwnersCRUDAndMarker(t *testing.T) {
	f, m, p, ws := projectsHostFixture(t)
	r, e := composeProjects(context.Background(), f.store, f.tokens, p, m, f.bus)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { r.Close() })
	if !r.repo.UsesStore(f.store) {
		t.Fatal("foreign repo")
	}
	sub := f.bus.Subscribe()
	defer sub.Close()
	h := dispatchProjects(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, f.request("POST", "/api/v1/workspaces/"+ws+"/projects", `{"name":"actual project"}`))
	status(t, w, 200)
	id := jsonBody(t, w)["id"].(string)
	if _, e = r.repo.Get(context.Background(), id); e != nil {
		t.Fatal(e)
	}
	if _, e = sub.TryRecv(); !errors.Is(e, events.ErrEmpty) {
		t.Fatal("invented project broadcast", e)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, f.request("DELETE", "/api/v1/projects/"+id, ""))
	status(t, w, 405)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, f.request("GET", "/api/v1/projects/"+id+"/unknown", ""))
	status(t, w, 418)
	if e = r.Close(); e != nil {
		t.Fatal(e)
	}
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(f.dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	if other, e := composeProjects(context.Background(), f.store, f.tokens, p, m, f.bus); e == nil {
		other.Close()
		t.Fatal("validation profile accepted")
	}
}
func TestProjectsHostAcceptedReadCallbackJoinedAndLateBodyUntouched(t *testing.T) {
	f, m, p, ws := projectsHostFixture(t)
	r, e := composeProjects(context.Background(), f.store, f.tokens, p, m, f.bus)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { r.Close() })
	body := &automationBlockedBody{entered: make(chan struct{}), closed: make(chan struct{}), release: make(chan struct{}), readDone: make(chan struct{})}
	q := f.request("POST", "/api/v1/workspaces/"+ws+"/projects", `{`)
	q.Body = body
	done := make(chan struct{})
	go func() { defer close(done); r.ServeHTTP(httptest.NewRecorder(), q) }()
	select {
	case <-body.entered:
	case <-time.After(2 * time.Second):
		close(body.release)
		t.Fatal("not read")
	}
	joined := make(chan struct{})
	go func() { defer close(joined); r.Close() }()
	select {
	case <-body.closed:
	case <-time.After(2 * time.Second):
		close(body.release)
		t.Fatal("not closed")
	}
	select {
	case <-joined:
		close(body.release)
		t.Fatal("escaped original Close")
	default:
	}
	if e = f.store.Reader.Ping(); e != nil {
		close(body.release)
		t.Fatal(e)
	}
	close(body.release)
	select {
	case <-joined:
	case <-time.After(2 * time.Second):
		t.Fatal("did not join")
	}
	<-done
	late := &automationUntouchedBody{}
	q = f.request("POST", "/api/v1/workspaces/"+ws+"/projects", `{`)
	q.Body = late
	r.ServeHTTP(httptest.NewRecorder(), q)
	if late.reads != 0 || late.closes != 0 {
		t.Fatal("late body touched")
	}
}
func TestProjectsHostRejectsForeignBorrowedAuthority(t *testing.T) {
	f, m, p, _ := projectsHostFixture(t)
	other, foreign, _, _ := projectsHostFixture(t)
	if r, e := composeProjects(context.Background(), f.store, other.tokens, p, m, f.bus); e == nil {
		r.Close()
		t.Fatal("foreign tokens")
	}
	if r, e := composeProjects(context.Background(), f.store, f.tokens, p, foreign, f.bus); e == nil {
		r.Close()
		t.Fatal("foreign Manager")
	}
	if r, e := composeProjects(context.Background(), f.store, f.tokens, p, m, other.bus); e == nil {
		r.Close()
		t.Fatal("foreign bus")
	}
}

// projectsDeadlineJoinWriter lets Write return after cancellation while retaining
// the original deadline callback. Close must join that callback independently
// from when the caller goroutine executes its own post-ServeHTTP bookkeeping.
type projectsDeadlineJoinWriter struct {
	*assistantBlockedWriter
	deadlineEntered, deadlineRelease, deadlineDone chan struct{}
	deadlineEnter, deadlineAllow                   sync.Once
}

func (w *projectsDeadlineJoinWriter) SetWriteDeadline(deadline time.Time) error {
	err := w.assistantBlockedWriter.SetWriteDeadline(deadline)
	w.deadlineEnter.Do(func() {
		close(w.deadlineEntered)
		<-w.deadlineRelease
		close(w.deadlineDone)
	})
	return err
}
func (w *projectsDeadlineJoinWriter) releaseDeadline() {
	w.deadlineAllow.Do(func() { close(w.deadlineRelease) })
}

func TestProjectsHostCallerCancelAndBlockedResponseJoin(t *testing.T) {
	for _, mode := range []string{"owner", "caller"} {
		t.Run(mode, func(t *testing.T) {
			f, m, p, ws := projectsHostFixture(t)
			r, e := composeProjects(context.Background(), f.store, f.tokens, p, m, f.bus)
			if e != nil {
				t.Fatal(e)
			}
			writer := &projectsDeadlineJoinWriter{
				assistantBlockedWriter: &assistantBlockedWriter{ResponseRecorder: httptest.NewRecorder(), entered: make(chan struct{}), unblock: make(chan struct{})},
				deadlineEntered:        make(chan struct{}), deadlineRelease: make(chan struct{}), deadlineDone: make(chan struct{}),
			}
			handled, callerReturned, releaseCaller := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var callerRelease sync.Once
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			q := f.request("GET", "/api/v1/workspaces/"+ws+"/projects", "").WithContext(ctx)
			go func() {
				defer close(handled)
				r.ServeHTTP(writer, q)
				close(callerReturned)
				// An arbitrary caller continuation is outside runtime ownership.
				// Keep it late deliberately, rather than relying on scheduling.
				<-releaseCaller
			}()
			defer func() {
				writer.releaseDeadline()
				callerRelease.Do(func() { close(releaseCaller) })
				writer.assistantBlockedWriter.SetWriteDeadline(time.Now())
				<-handled
				r.Close()
			}()
			select {
			case <-writer.entered:
			case <-time.After(time.Second):
				t.Fatal("response never blocked")
			}
			closed := make(chan struct{})
			if mode == "caller" {
				cancel()
			}
			go func() { defer close(closed); r.Close() }()
			select {
			case <-writer.deadlineEntered:
			case <-time.After(time.Second):
				t.Fatal("response deadline callback never entered")
			}
			select {
			case <-closed:
				t.Fatal("close escaped the original response deadline callback")
			default:
			}
			writer.releaseDeadline()
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("response not interrupted and joined")
			}
			select {
			case <-writer.deadlineDone:
			default:
				t.Fatal("response deadline callback escaped close")
			}
			select {
			case <-callerReturned:
			case <-time.After(time.Second):
				t.Fatal("ServeHTTP did not return after its owned work joined")
			}
			select {
			case <-handled:
				t.Fatal("caller continuation did not remain behind its explicit gate")
			default:
			}
			callerRelease.Do(func() { close(releaseCaller) })
			select {
			case <-handled:
			case <-time.After(time.Second):
				t.Fatal("handler escaped close")
			}
		})
	}
}
func TestProjectsHostActualManagedRootReadOnlyMCPAndShare(t *testing.T) {
	f, m, p, ws := projectsHostFixture(t)
	r, e := composeProjects(context.Background(), f.store, f.tokens, p, m, f.bus)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	ctx := context.Background()
	a, e := f.tokens.Authenticate(ctx, f.token)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws, Kind: sessionmodel.Agent, Provider: "private-not-launched", Title: "private", CWD: t.TempDir(), CreatedBy: a.EffectiveUser.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := f.tokens.IssueSessionAPIToken(ctx, a.EffectiveUser.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/" + ws + "/projects"
	status(t, call(t, r, "POST", path, `{`, managed, nil), 403)
	status(t, call(t, r, "GET", path, "", managed, nil), 200)
	status(t, call(t, r, "HEAD", path, "", managed, nil), 200)
	if e = sessionsrepo.New(f.store).ReplaceMetaKeys(ctx, row.ID, json.RawMessage(`{"read_only":false}`)); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, r, "POST", path, `{"name":"managed root ordinary source write"}`, managed, nil), 200)
	mcp, e := f.tokens.IssueMCPToken(ctx, a.EffectiveUser.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, r, "GET", path, "", mcp, nil), 403)
	share, _, e := f.tokens.IssueShareToken(ctx, a.EffectiveUser.ID, row.ID, auth.Editor, 60, nil)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, r, "GET", path, "", share, nil), 403)
}
