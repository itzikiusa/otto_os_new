package daemon

import (
	"context"
	"errors"
	"io"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/projectshttp"
	"otto/internal/projectsrepo"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"sync"
	"time"
)

// projectsRuntime owns admission/cancellation only. The actual Manager is
// borrowed for the selected profile identity; these routes never spawn PTYs.
type projectsRuntime struct {
	repo     *projectsrepo.Repository
	handler  http.Handler
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
}

func composeProjects(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, bus *events.Bus) (*projectsRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !manager.DependenciesMatch(store, bus) {
		return nil, errors.New("Projects requires actual lifetime and same selected Store, auth, policy, Manager and Bus")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	repo := projectsrepo.New(store)
	h, e := projectshttp.New(projectshttp.Options{Store: store, Repo: repo, Resolve: awsFullAuthContext(tokens), Guard: func(q *http.Request, a auth.Context, _ string) error { return policy.managedWrite(q, a) }})
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	return &projectsRuntime{repo: repo, handler: h, ctx: ctx, cancel: cancel}, nil
}

type projectsBody struct {
	io.ReadCloser
	ctx    context.Context
	writer http.ResponseWriter
	once   sync.Once
	stop   func() bool
	done   chan struct{}
}

func (b *projectsBody) Read(p []byte) (int, error) {
	b.once.Do(func() {
		b.done = make(chan struct{})
		b.stop = context.AfterFunc(b.ctx, func() {
			defer close(b.done)
			_ = http.NewResponseController(b.writer).SetReadDeadline(time.Now())
			_ = b.ReadCloser.Close()
		})
	})
	return b.ReadCloser.Read(p)
}
func (b *projectsBody) join() {
	if b.stop != nil && !b.stop() {
		<-b.done
	}
}
func (r *projectsRuntime) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, q, 503, core.Problem{Code: "upstream", Message: "upstream: Projects shutting down"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(q.Context())
	ownerDone := make(chan struct{})
	stopOwner := context.AfterFunc(r.ctx, func() { defer close(ownerDone); cancel() })
	writeDone := make(chan struct{})
	stopWrite := context.AfterFunc(ctx, func() { defer close(writeDone); _ = http.NewResponseController(w).SetWriteDeadline(time.Now()) })
	body := &projectsBody{ReadCloser: q.Body, ctx: ctx, writer: w}
	q = q.Clone(ctx)
	if q.Body != nil {
		q.Body = body
	}
	defer func() {
		if !stopOwner() {
			<-ownerDone
		}
		body.join()
		if !stopWrite() {
			<-writeDone
		}
		cancel()
	}()
	r.handler.ServeHTTP(w, q)
}
func (r *projectsRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() { r.mu.Lock(); r.closed = true; r.cancel(); r.mu.Unlock(); r.requests.Wait() })
	return nil
}
func dispatchProjects(next http.Handler, runtime *projectsRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil && projectshttp.HandlesHTTP(r.URL.EscapedPath()) {
			runtime.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

var projectsRoutes = []authRoute{{"/api/v1/workspaces/:id/projects", []string{"GET", "HEAD", "POST"}}, {"/api/v1/projects/:id", []string{"GET", "HEAD", "PUT"}}, {"/api/v1/projects/:id/sessions", []string{"GET", "HEAD"}}}
