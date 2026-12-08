package daemon

import (
	"context"
	"errors"
	"net/http"
	"os"
	"otto/internal/telemetryrequest"
	"sync"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/snips"
	"otto/internal/snipshttp"
	"otto/internal/state"
)

// Snips are source file-backed screenshots/sidecars under the daemon's owned
// data directory. SQLite is borrowed only for existing authentication and Agents
// grants/managed policy, never a replacement Snips DAO. Capture/clipboard use the
// source environment seam: private fixtures must inject OTTO_E2E plus a private
// OTTO_SNIP_CAPTURE_CMD through ProviderHost.LookupEnv.
type snipsRuntime struct {
	service  *snips.Service
	handler  http.Handler
	tokens   *auth.Repo
	policy   authRoutePolicy
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
}

func composeSnips(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, options BootOptions) (*snipsRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || policy.store != store || policy.grants == nil {
		return nil, errors.New("Snips composition requires actual lifetime, owned state, authentication and shared policy/grants")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	// Refuse copied validation profiles before environment evaluation, media
	// construction or any potential capture/clipboard child can be admitted.
	if err = refuseValidationOnly(dir); err != nil {
		return nil, err
	}
	lookup := options.ProviderHost.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}
	service, err := snips.New(dir, snips.Options{LookupEnv: lookup})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	return &snipsRuntime{service: service, handler: snipshttp.New(service), tokens: tokens, policy: policy, ctx: ctx, cancel: cancel}, nil
}

func (r *snipsRuntime) authorize(request *http.Request) error {
	a, ok := request.Context().Value(resolvedFeatureKey{}).(auth.Context)
	if !ok {
		var err error
		a, err = awsFullAuthContext(r.tokens)(request)
		if err != nil {
			return err
		}
	}
	human := a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
	read := request.Method == http.MethodGet || request.Method == http.MethodHead || request.Method == http.MethodOptions
	*request = *request.WithContext(auth.WithRequestCredential(request.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	// Frozen feature_guard ordering: restricted MCP, central RO, share/OTP,
	// then source policy.rs:532 Agents axis, before JSON/body extraction.
	if a.MCPOnly {
		return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
	}
	if err := r.policy.managedWrite(request, a); err != nil {
		return err
	}
	if a.Scope != nil {
		if a.Scope.OTPPending {
			return forbidden("share requires email-OTP verification")
		}
		return forbidden("share token is scoped to a single session")
	}
	need := access.Edit
	// Deliberately GET only: source policy uses `method == GET`, so implicit
	// HEAD routes require Edit even though managed RO sees them as reads.
	if request.Method == http.MethodGet {
		need = access.View
	}
	return r.policy.grants.CheckGlobal(request.Context(), a.EffectiveUser, access.Agents, need, "requires agents:"+need.String())
}

func (r *snipsRuntime) serveHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, request, http.StatusServiceUnavailable, core.Problem{Code: "upstream", Message: "upstream: Snips service shutting down"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(request.Context())
	originalBody := request.Body
	interrupted := make(chan struct{})
	stop := context.AfterFunc(r.ctx, func() {
		defer close(interrupted)
		cancel() // Cancels and drains the service's actual capture/clipboard child.
		_ = http.NewResponseController(w).SetReadDeadline(time.Now())
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now())
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stop() {
			<-interrupted
		}
		cancel()
	}()
	request = request.WithContext(ctx)
	if err := r.authorize(request); err != nil {
		status, body := core.AsProblem(err)
		writeJSON(w, request, status, body)
		return
	}
	// Original writer is passed through, preserving ResponseController/Unwrap
	// and the leaf's file caching, body limits, method and extraction behavior.
	r.handler.ServeHTTP(w, request)
}

// Close fences/cancels/joins accepted handlers, original body-close callbacks
// and actual synchronous Capture/clipboard subprocess waits before root closes
// borrowed state or events. It owns no daemon-global resources or user files.
func (r *snipsRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		r.requests.Wait()
	})
}

func dispatchSnips(next http.Handler, runtime *snipsRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if pattern := snipshttp.MatchedTemplate(request.URL.EscapedPath()); pattern != "" {
			telemetryrequest.SelectedRoute(request, pattern)
			runtime.serveHTTP(w, request)
			return
		}
		next.ServeHTTP(w, request)
	})
}
