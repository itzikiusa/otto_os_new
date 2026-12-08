package daemon

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/issues"
	"otto/internal/issueshttp"
	"otto/internal/state"
)

// The daemon owns only its Issues requests and client pool. Store and Secrets
// remain borrowed. Close cancels and joins accepted handlers before idle clients
// are closed and the composition root may release state/credentials.
type issuesRuntime struct {
	handler  *issueshttp.Handler
	repo     *issues.Repository
	clients  *issues.ClientPool
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
}

func composeIssues(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, options BootOptions) (*issuesRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil {
		return nil, errors.New("Issues composition requires actual lifetime, owned state and authentication")
	}
	credentials := options.Secrets
	if credentials == nil {
		dir, err := ownedStateDirectory(parent, store)
		if err != nil {
			return nil, err
		}
		credentials = ownedCredentials(dir)
	}
	ctx, cancel := context.WithCancel(parent)
	runtime := &issuesRuntime{repo: issues.NewRepository(store), clients: issues.NewClientPool(), ctx: ctx, cancel: cancel}
	handler, err := issueshttp.New(issueshttp.Options{Store: store, Repo: runtime.repo, Secrets: credentials, Clients: runtime.clients,
		Resolve: func(r *http.Request) (auth.Context, error) {
			header := r.Header.Get("Authorization")
			if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
				return auth.Context{}, core.Error{Kind: core.Unauthorized}
			}
			// Preserve full real/effective identity, managed/MCP/share restrictions. The
			// source adapter stamps credential authority and applies owner/feature gates.
			return tokens.Authenticate(r.Context(), header[7:])
		},
		Guard: func(r *http.Request, a auth.Context, _ string) error { return policy.managedWrite(r, a) },
	})
	if err != nil {
		runtime.Close()
		return nil, err
	}
	runtime.handler = handler
	return runtime, nil
}

func (r *issuesRuntime) serveHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		// Shutdown admission is an explicit host lifecycle boundary; ordinary route
		// statuses, extraction and authorization remain owned by issueshttp.
		http.Error(w, "Issues runtime is closed", http.StatusServiceUnavailable)
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(request.Context())
	// Own admitted extraction as well as provider work. Cancellation alone
	// cannot release a Body.Read; interrupt the original transport before
	// closing its body, then join this callback before releasing admission.
	interrupted := make(chan struct{})
	stop := context.AfterFunc(r.ctx, func() {
		defer close(interrupted)
		cancel()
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
	// Pass the original writer through to retain the existing hostguard chain.
	r.handler.ServeHTTP(w, request.WithContext(ctx))
}

func (r *issuesRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		r.requests.Wait()
		r.clients.CloseIdleConnections()
	})
}

func dispatchIssues(next http.Handler, runtime *issuesRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime.handler.Handles(r) {
			runtime.serveHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
