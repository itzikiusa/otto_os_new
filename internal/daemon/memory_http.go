package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mcp/caller"
	"otto/internal/memoryhttp"
	"otto/internal/state"
	"strings"
	"sync"
	"time"
)

// memoryHTTPRuntime owns HTTP admission and cancellation only. Stop this and
// every other Memory borrower before the actual shared memoryRuntime owner.
type memoryHTTPRuntime struct {
	memory   *memoryRuntime
	leaf     *memoryhttp.Handler
	resolve  func(*http.Request) (auth.Context, error)
	store    *state.Store
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
}

func composeMemoryHTTP(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, memoryOwner *memoryRuntime) (*memoryHTTPRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || !tokens.UsesStore(store) || policy.store != store || !policy.grants.UsesStore(store) || !memoryOwner.available(store) || !memoryOwner.service.UsesStore(store) {
		return nil, errors.New("Memory HTTP composition requires same actual Memory owner, state, authentication, grants and lifetime")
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
	resolve := memoryHTTPResolve(tokens)
	leaf, e := memoryhttp.New(memoryhttp.Options{Memory: memoryOwner.service, Store: store, Resolve: resolve, Guard: memoryHTTPGuard(policy)})
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	return &memoryHTTPRuntime{memory: memoryOwner, leaf: leaf, resolve: resolve, store: store, ctx: ctx, cancel: cancel}, nil
}
func memoryHTTPResolve(tokens *auth.Repo) func(*http.Request) (auth.Context, error) {
	return func(request *http.Request) (auth.Context, error) {
		a, ok := request.Context().Value(resolvedFeatureKey{}).(auth.Context)
		if !ok {
			var e error
			a, e = awsFullAuthContext(tokens)(request)
			if e != nil {
				return a, e
			}
		}
		if a.EffectiveUser.ID == "" {
			return a, core.Error{Kind: core.Unauthorized}
		}
		human := caller.IsHuman(a)
		read := request.Method == "GET" || request.Method == "HEAD" || request.Method == "OPTIONS"
		*request = *request.WithContext(auth.WithRequestCredential(request.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
		return a, nil
	}
}
func memoryHTTPGuard(policy authRoutePolicy) func(*http.Request, auth.Context, string) error {
	return func(request *http.Request, a auth.Context, pattern string) error {
		if a.MCPOnly {
			return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}
		if !agentpolicy.ReadOnlyRouteAllowed(request.Method, pattern) {
			if e := policy.managedWrite(request, a); e != nil {
				return e
			}
		}
		if a.Scope != nil {
			if a.Scope.OTPPending {
				return forbidden("share requires email-OTP verification")
			}
			return forbidden("share token is scoped to a single session")
		}
		// Frozen source policy.rs803-815: no Memory Feature enum/exemption.
		// Product View is GET or POST search; HEAD and POST recall remain Edit.
		p := strings.TrimPrefix(pattern, "/api/v1")
		if !strings.HasPrefix(p, "/workspaces/{ws}/memories") && !strings.HasPrefix(p, "/workspaces/{ws}/memory/") {
			return forbidden("route not permitted")
		}
		need := access.Edit
		if request.Method == "GET" || p == "/workspaces/{ws}/memory/search" {
			need = access.View
		}
		return policy.grants.CheckGlobal(request.Context(), a.EffectiveUser, access.Product, need, "requires product:"+need.String())
	}
}
func (r *memoryHTTPRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil || !r.memory.available(r.store) {
		r.mu.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: Memory HTTP service shutting down"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	originalBody, originalWriter := request.Body, w
	ctx, cancel := context.WithCancel(request.Context())
	lifetimeDone := make(chan struct{})
	stopLifetime := context.AfterFunc(r.ctx, func() { defer close(lifetimeDone); cancel() })
	bodyDone := make(chan struct{})
	stopBody := context.AfterFunc(ctx, func() {
		defer close(bodyDone)
		_ = http.NewResponseController(originalWriter).SetReadDeadline(time.Now())
		_ = http.NewResponseController(originalWriter).SetWriteDeadline(time.Now())
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stopLifetime() {
			<-lifetimeDone
		}
		if !stopBody() {
			<-bodyDone
		}
		cancel()
	}()
	request = request.WithContext(ctx)
	// Source lib.rs wraps all module routes auth -> scratch -> feature. Scratch
	// refusal is an empty 404 and must precede MCP/share/Product guard replies.
	if !scratchPathAllowed(request.URL.EscapedPath()) {
		if _, e := r.resolve(request); e != nil {
			status, p := core.AsProblem(e)
			writeJSON(w, request, status, p)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		return
	}
	r.leaf.ServeHTTP(w, request)
}
func (r *memoryHTTPRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() { r.mu.Lock(); r.closed = true; r.cancel(); r.mu.Unlock(); r.requests.Wait() })
	return nil
}
func dispatchMemoryHTTP(next http.Handler, runtime *memoryHTTPRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil && memoryhttp.Handles(r.URL.EscapedPath()) {
			runtime.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
