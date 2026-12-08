package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/auth"
	"otto/internal/bundledskills"
	"otto/internal/bundledskillshttp"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/state"
	"otto/internal/transcript"
	"path/filepath"
	"sync"
	"time"
)

// bundledSkillsRuntime owns admitted HTTP and cancellation callbacks, borrowing
// exactly the app's Library, authentication and Store. The actual service has
// no worker, scheduler or automatic install; only explicit POST mutates files.
type bundledSkillsRuntime struct {
	service  *bundledskills.Service
	handler  *bundledskillshttp.Handler
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
}

func composeBundledSkills(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, library *contextengine.Library, options BootOptions) (*bundledSkillsRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || !tokens.UsesStore(store) || policy.store != store || !policy.grants.UsesStore(store) || library == nil {
		return nil, errors.New("bundled skills require actual lifetime/state/auth/policy and shared context library")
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
	if !transcript.PathEqual(library.Root, filepath.Join(dir, "library")) {
		return nil, errors.New("bundled skills require the owned profile's existing context library")
	}
	env := libraryEnvironment(options)
	service, e := bundledskills.New(library, contextengine.ProviderSkillDirs(env, filepath.Join(dir, "tmp")))
	if e != nil {
		return nil, e
	}
	leaf, e := bundledskillshttp.New(bundledskillshttp.Options{Service: service, Resolve: awsFullAuthContext(tokens), Policy: bundledskillshttp.NewPolicy(store, func(r *http.Request, a auth.Context, _ string) error { return policy.managedWrite(r, a) })})
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	return &bundledSkillsRuntime{service: service, handler: leaf, ctx: ctx, cancel: cancel}, nil
}

type bundledSkillsHeadWriter struct{ http.ResponseWriter }

func (w bundledSkillsHeadWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w bundledSkillsHeadWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (r *bundledSkillsRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	originalBody, originalWriter := request.Body, w
	if request.Method == "HEAD" {
		w = bundledSkillsHeadWriter{w}
	}
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: bundled skills service shutting down"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(request.Context())
	lifetimeJoined := make(chan struct{})
	stopLifetime := context.AfterFunc(r.ctx, func() { defer close(lifetimeJoined); cancel() })
	interrupted := make(chan struct{})
	stopIO := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		controller := http.NewResponseController(originalWriter)
		_ = controller.SetReadDeadline(time.Now())
		_ = controller.SetWriteDeadline(time.Now())
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stopLifetime() {
			<-lifetimeJoined
		}
		if !stopIO() {
			<-interrupted
		}
		cancel()
	}()
	r.handler.ServeHTTP(w, request.WithContext(ctx))
}
func (r *bundledSkillsRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() { r.mu.Lock(); r.closed = true; r.cancel(); r.mu.Unlock(); r.requests.Wait() })
	return nil
}
func dispatchBundledSkills(next http.Handler, runtime *bundledSkillsRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil && runtime.handler.Handles(r) {
			runtime.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
