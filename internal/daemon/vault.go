package daemon

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"otto/internal/telemetryrequest"
	"strings"
	"sync"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/secretpaths"
	"otto/internal/state"
	"otto/internal/vault"
)

type vaultBootOptions struct {
	Home         string
	LogDir       string
	DisableWatch bool
	Logger       *slog.Logger
	Environment  []string
}

// Vault owns accepted HTTP work, including authentication/extraction before an
// engine method admits its task. The lifecycle-owned Store remains borrowed.
type vaultRuntime struct {
	engine   *vault.Engine
	handler  http.Handler
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
}

func composeVault(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, options vaultBootOptions) (*vaultRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || options.Home == "" {
		return nil, errors.New("Vault composition requires actual lifetime, owned state, authentication and captured HOME")
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	runtime := &vaultRuntime{ctx: ctx, cancel: cancel}
	protected := secretpaths.NewProtectedSet(secretpaths.Env{Home: options.Home, DataDir: dir, LogDir: options.LogDir})
	runtime.engine, err = vault.New(ctx, store, vault.Options{
		Home: &options.Home, Policy: protected, DisableWatch: options.DisableWatch, Logger: options.Logger,
		ProjectNoteBody: installedVaultNoteProjector(dir, options.Environment),
		ProjectGraph:    installedVaultGraphProjector(dir, options.Environment),
	})
	if err != nil {
		cancel()
		return nil, err
	}
	runtime.handler, err = vault.NewHTTP(vault.HTTPOptions{Engine: runtime.engine,
		Resolve: func(r *http.Request) (auth.Context, error) {
			if a, ok := r.Context().Value(resolvedFeatureKey{}).(auth.Context); ok {
				return a, nil
			}
			header := r.Header.Get("Authorization")
			if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
				return auth.Context{}, core.Error{Kind: core.Unauthorized}
			}
			// The Vault handler applies MCP-only/share restrictions before source
			// route policy/extraction while retaining full authenticated identity.
			return tokens.Authenticate(r.Context(), header[7:])
		},
		Policy: vault.NewHTTPPolicy(store, func(r *http.Request, a auth.Context, _ string) error { return policy.managedWrite(r, a) }),
	})
	if err != nil {
		runtime.Close()
		return nil, err
	}
	return runtime, nil
}
func (r *vaultRuntime) serveHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		http.Error(w, "Vault runtime is closed", http.StatusServiceUnavailable)
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(request.Context())
	// Cancel SQL and unblock a pending transport/body read before joining the
	// accepted handler. Keep the original writer and its hostguard interfaces.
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
	r.handler.ServeHTTP(w, request.WithContext(ctx))
}
func (r *vaultRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		r.requests.Wait()
		if r.engine != nil {
			r.engine.Close()
		}
	})
}

// Exact source route shapes are delegated for every method: the Vault adapter
// owns source 405/Allow semantics. Unknown paths continue to the host fallback.
var vaultRoutes = []authRoute{
	{"/api/v1/workspaces/:ws/vault/vaults", []string{"GET", "HEAD", "POST"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id", []string{"PATCH", "DELETE"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/rescan", []string{"POST"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/status", []string{"GET", "HEAD"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/dir", []string{"GET", "HEAD"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/note", []string{"GET", "HEAD", "PUT", "DELETE"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/file", []string{"PUT"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/asset", []string{"GET", "HEAD"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/backlinks", []string{"GET", "HEAD"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/switcher", []string{"GET", "HEAD"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/tags", []string{"GET", "HEAD"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/graph", []string{"GET", "HEAD"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/rename", []string{"POST"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/folder", []string{"POST"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/search", []string{"POST"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/okf/validate", []string{"POST"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/okf/indexes", []string{"POST"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/trash", []string{"GET", "HEAD"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/trash/:entry/restore", []string{"POST"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/history", []string{"GET", "HEAD"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/history/:entry", []string{"GET", "HEAD"}},
	{"/api/v1/workspaces/:ws/vault/vaults/:id/history/:entry/restore", []string{"POST"}},
}

func dispatchVault(next http.Handler, runtime *vaultRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, route := range vaultRoutes {
			if matchedRoute(r.URL.EscapedPath(), route.path) {
				telemetryrequest.SelectedRoute(r, route.path)
				runtime.serveHTTP(w, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
