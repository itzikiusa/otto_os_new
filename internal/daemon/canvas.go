package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/telemetryrequest"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/canvas"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Canvas borrows its store, manager and event bus. Its host lifetime owns every
// admitted HTTP handler, including authentication and extraction before DAO IO.
// Close must precede closure of those borrowed dependencies.
type canvasRuntime struct {
	repo     *canvas.Repo
	assist   *canvas.Assist
	handler  http.Handler
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
}

// With no assist options, the helper retains the existing CRUD/ref surface.
// Configured assist borrows the application's existing database-assistant turn
// service; it must close before databaseRuntime closes that shared service.
type canvasBootOptions struct {
	Home      string
	Providers *meta.Registry
	Assistant *databaseAssistantRuntime
}

func composeCanvas(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, bus *events.Bus, options ...canvasBootOptions) (*canvasRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || manager == nil || bus == nil {
		return nil, errors.New("Canvas composition requires actual lifetime, owned state, authentication, manager and events")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if len(options) > 1 {
		return nil, errors.New("Canvas composition requires one unambiguous assist configuration")
	}
	if len(options) == 1 {
		o := options[0]
		if o.Home == "" || !filepath.IsAbs(o.Home) || o.Providers == nil || o.Assistant == nil || o.Assistant.turns == nil {
			return nil, errors.New("Canvas assist composition requires captured absolute HOME, actual provider registry and shared database-assistant turns")
		}
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	// Direct composition must not turn a copied validation profile into a live
	// agent producer, even when the outer Server.Run gate was not involved.
	if err = refuseValidationOnly(dir); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	runtime := &canvasRuntime{ctx: ctx, cancel: cancel, repo: canvas.NewRepo(store)}
	if len(options) == 1 {
		o := options[0]
		resolver, e := providerresolve.New(store, o.Providers)
		if e != nil {
			runtime.Close()
			return nil, e
		}
		runtime.assist, err = canvas.NewAssist(ctx, canvas.AssistOptions{Repo: runtime.repo, Manager: manager, Runs: o.Assistant.turns, Workspaces: workspaces.New(store), Providers: resolver, Trust: sessionmanager.NewTrustStore(o.Home), Roles: access.NewRoleChecker(store), Events: bus, DataDir: dir})
		if err != nil {
			runtime.Close()
			return nil, err
		}
	}
	handler, err := canvas.NewHTTP(canvas.HTTPOptions{Repo: runtime.repo, Manager: manager, Events: bus, Assist: runtime.assist,
		Resolve: func(r *http.Request) (auth.Context, error) {
			if a, ok := r.Context().Value(resolvedFeatureKey{}).(auth.Context); ok {
				return a, nil
			}
			header := r.Header.Get("Authorization")
			if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
				return auth.Context{}, core.Error{Kind: core.Unauthorized}
			}
			// Retain real/effective identity and all token scopes. The leaf applies the
			// source MCP -> host credential -> share -> feature/workspace gate order.
			return tokens.Authenticate(r.Context(), header[7:])
		},
		Policy: canvas.NewHTTPPolicy(store, func(r *http.Request, a auth.Context, _ string) error { return policy.managedWrite(r, a) }),
	})
	if err != nil {
		runtime.Close()
		return nil, err
	}
	runtime.handler = handler
	return runtime, nil
}
func (r *canvasRuntime) serveHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		http.Error(w, "Canvas runtime is closed", http.StatusServiceUnavailable)
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(request.Context())
	interrupted := make(chan struct{})
	stop := context.AfterFunc(r.ctx, func() {
		defer close(interrupted)
		cancel()
		// Cancellation alone cannot release Body.Read. The original writer keeps
		// the host's ResponseController/Unwrap chain and socket read deadline.
		_ = http.NewResponseController(w).SetReadDeadline(time.Now())
		if request.Body != nil {
			_ = request.Body.Close()
		}
	})
	defer func() {
		if !stop() {
			<-interrupted
		}
		cancel()
	}()
	r.handler.ServeHTTP(w, request.WithContext(ctx))
}
func (r *canvasRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		r.requests.Wait()
		if r.assist != nil {
			r.assist.Close()
		}
	})
}

// Delegate every method on only the eight implemented source templates. The
// leaf owns method rejection/Allow, decoding and policy. Assist adds only its
// three exact source templates when the real service was constructed.
var canvasRoutes = []authRoute{
	{"/api/v1/canvas/scenes", []string{"GET", "HEAD"}},
	{"/api/v1/workspaces/:ws/canvas/scenes", []string{"GET", "HEAD", "POST"}},
	{"/api/v1/canvas/scenes/:id", []string{"GET", "HEAD", "PUT", "DELETE"}},
	{"/api/v1/canvas/scenes/:id/versions", []string{"GET", "HEAD"}},
	{"/api/v1/canvas/scenes/:id/versions/:vid/restore", []string{"POST"}},
	{"/api/v1/canvas/files/:sha", []string{"GET", "HEAD"}},
	{"/api/v1/sessions/:sid/canvas-refs", []string{"GET", "HEAD", "POST"}},
	{"/api/v1/sessions/:sid/canvas-refs/:scene_id", []string{"DELETE"}},
}

var canvasAssistRoutes = []authRoute{
	{"/api/v1/canvas/scenes/:id/assist", []string{"POST"}},
	{"/api/v1/canvas/scenes/:id/assist/stop", []string{"POST"}},
	{"/api/v1/canvas/assist/preview", []string{"POST"}},
}

func dispatchCanvas(next http.Handler, runtime *canvasRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, route := range canvasRoutes {
			if matchedRoute(r.URL.EscapedPath(), route.path) {
				telemetryrequest.SelectedRoute(r, route.path)
				runtime.serveHTTP(w, r)
				return
			}
		}
		if runtime.assist != nil {
			for _, route := range canvasAssistRoutes {
				if matchedRoute(r.URL.EscapedPath(), route.path) {
					telemetryrequest.SelectedRoute(r, route.path)
					runtime.serveHTTP(w, r)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}
