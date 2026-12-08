package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/auth"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/insightsarchive"
	"otto/internal/insightsroute"
	"otto/internal/mcp/caller"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type insightsHostOptions struct {
	Home              string
	Library           *contextengine.Library
	Providers         *meta.Registry
	ReadSavedReport   insightsarchive.SavedReportReader
	ReadLatestReports insightsarchive.LatestReportsReader
	disableBuiltin    bool
}
type insightsHTTPHandler interface {
	http.Handler
	Handles(*http.Request) bool
}
type insightsService interface {
	Start() error
	Close(context.Context) error
	UsesStore(*state.Store) bool
	UsesManager(*sessionmanager.Manager) bool
	Directory() string
}

type insightsRuntime struct {
	service  insightsService
	handler  insightsHTTPHandler
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	joined   chan struct{}
}

func composeInsights(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, bus *events.Bus, o insightsHostOptions) (*insightsRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || manager == nil || !manager.DependenciesMatch(store, bus) || !manager.UsesProviders(o.Providers) || !manager.UsesHome(o.Home) || !filepath.IsAbs(o.Home) || o.Library == nil {
		return nil, errors.New("Insights composition requires actual shared state/auth/policy/events/manager/providers/library and captured home")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e := refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	if o.Library.Root != filepath.Join(dir, "library") {
		return nil, errors.New("Insights requires the actual selected profile library")
	}
	ctx, cancel := context.WithCancel(parent)
	r := &insightsRuntime{ctx: ctx, cancel: cancel}
	admission := insightsroute.Options{Store: store, Resolve: func(request *http.Request) (auth.Context, error) {
		if a, ok := request.Context().Value(resolvedFeatureKey{}).(auth.Context); ok {
			return a, nil
		}
		header := request.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return tokens.Authenticate(request.Context(), header[7:])
	}, Guard: func(request *http.Request, a auth.Context, pattern string) error {
		write := request.Method != "GET" && request.Method != "HEAD" && request.Method != "OPTIONS"
		if write && pattern == "/api/v1/insights/config" && !caller.IsHuman(a) {
			return forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
		}
		return policy.managedWrite(request, a)
	}}
	if builtinInsightsEditionDisabled || o.disableBuiltin {
		r.handler, e = composeInstalledInsights(admission, transcript.JoinPath(dir, "insights"), o)
	} else {
		r.service, r.handler, e = composeBuiltinInsights(ctx, admission, manager, bus, o)
	}
	if e != nil {
		cancel()
		if r.service != nil {
			_ = r.service.Close(context.Background())
		}
		return nil, e
	}
	return r, nil
}
func (r *insightsRuntime) Start() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx.Err() != nil {
		return errors.New("Insights runtime is shutting down")
	}
	if r.service == nil {
		return nil
	}
	return r.service.Start()
}
func (r *insightsRuntime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		r.cancel()
		r.joined = make(chan struct{})
		go func() { r.requests.Wait(); close(r.joined) }()
	}
	joined := r.joined
	r.mu.Unlock()
	select {
	case <-joined:
	case <-ctx.Done():
		return ctx.Err()
	}
	if r.service == nil {
		return nil
	}
	return r.service.Close(ctx)
}
func (r *insightsRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: insights service shutting down"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	originalBody, originalWriter := request.Body, w
	ctx, cancel := context.WithCancel(request.Context())
	lifetimeDone := make(chan struct{})
	stopLifetime := context.AfterFunc(r.ctx, func() { defer close(lifetimeDone); cancel() })
	interrupted := make(chan struct{})
	stopTransport := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		controller := http.NewResponseController(originalWriter)
		now := time.Now()
		_ = controller.SetReadDeadline(now)
		_ = controller.SetWriteDeadline(now)
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stopLifetime() {
			<-lifetimeDone
		}
		if !stopTransport() {
			<-interrupted
		}
		cancel()
	}()
	r.handler.ServeHTTP(w, request.WithContext(ctx))
}
func dispatchInsights(next http.Handler, runtime *insightsRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil && runtime.handler.Handles(r) {
			runtime.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
