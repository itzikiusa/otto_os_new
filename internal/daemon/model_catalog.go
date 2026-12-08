package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/modelcatalog"
	"otto/internal/state"
	"sync"
	"time"
)

type modelCatalogRuntime struct {
	dir      string
	service  *modelcatalog.Service
	tokens   *auth.Repo
	policy   authRoutePolicy
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
}

func composeModelCatalog(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, options modelcatalog.Options) (*modelCatalogRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) {
		return nil, errors.New("model catalog requires actual lifetime, state, authentication and shared grants")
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
	ctx, cancel := context.WithCancel(parent)
	service, e := modelcatalog.New(ctx, store, options)
	if e != nil {
		cancel()
		return nil, e
	}
	return &modelCatalogRuntime{dir: dir, service: service, tokens: tokens, policy: policy, ctx: ctx, cancel: cancel}, nil
}
func (r *modelCatalogRuntime) Start(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx.Err() != nil {
		return errors.New("model catalog shutting down")
	}
	if e := refuseValidationOnly(r.dir); e != nil {
		return e
	}
	return r.service.Start(ctx)
}
func (r *modelCatalogRuntime) Close() {
	if r != nil {
		r.once.Do(func() {
			r.mu.Lock()
			r.closed = true
			r.cancel()
			r.mu.Unlock()
			r.requests.Wait()
			r.service.Close()
		})
	}
}
func modelCatalogHandles(q *http.Request) bool {
	p := q.URL.EscapedPath()
	return p == "/api/v1/providers/models" || p == "/api/v1/providers/models/refresh"
}
func (r *modelCatalogRuntime) authorize(q *http.Request) error {
	a, ok := q.Context().Value(resolvedFeatureKey{}).(auth.Context)
	if !ok {
		var e error
		a, e = awsFullAuthContext(r.tokens)(q)
		if e != nil {
			return e
		}
	}
	human := a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
	read := q.Method == http.MethodGet || q.Method == http.MethodHead || q.Method == http.MethodOptions
	*q = *q.WithContext(auth.WithRequestCredential(q.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if a.MCPOnly {
		return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
	}
	if e := r.policy.managedWrite(q, a); e != nil {
		return e
	}
	if a.Scope != nil {
		if a.Scope.OTPPending {
			return forbidden("share requires email-OTP verification")
		}
		return forbidden("share token is scoped to a single session")
	}
	need := access.View
	if q.URL.EscapedPath() == "/api/v1/providers/models/refresh" {
		need = access.Edit
	}
	return r.policy.grants.CheckGlobal(q.Context(), a.EffectiveUser, access.Agents, need, "requires agents:"+need.String())
}
func (r *modelCatalogRuntime) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, q, 503, core.Problem{Code: "upstream", Message: "upstream: Model catalog shutting down"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(q.Context())
	originalBody := q.Body
	done := make(chan struct{})
	stop := context.AfterFunc(r.ctx, func() {
		defer close(done)
		cancel()
		_ = http.NewResponseController(w).SetReadDeadline(time.Now())
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now())
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stop() {
			<-done
		}
		cancel()
	}()
	q = q.WithContext(ctx)
	path := q.URL.EscapedPath()
	allow := ""
	switch path {
	case "/api/v1/providers/models":
		allow = "GET,HEAD"
	case "/api/v1/providers/models/refresh":
		allow = "POST"
	default:
		w.WriteHeader(404)
		return
	}
	if path == "/api/v1/providers/models" && q.Method != http.MethodGet && q.Method != http.MethodHead || path == "/api/v1/providers/models/refresh" && q.Method != http.MethodPost {
		w.Header().Set("Allow", allow)
		w.WriteHeader(405)
		return
	}
	if e := r.authorize(q); e != nil {
		status, p := core.AsProblem(e)
		writeJSON(w, q, status, p)
		return
	}
	var v modelcatalog.Response
	var e error
	if path == "/api/v1/providers/models/refresh" {
		fields, ok := httpjson.OptionalDecode(w, q, httpjson.Schema{Name: "RefreshReq", Fields: []httpjson.Field{{Name: "provider", Kind: httpjson.String, Nullable: true, Default: true}}})
		if !ok {
			return
		}
		v, e = r.service.Refresh(ctx, httpjson.StringField(fields, "provider"))
	} else {
		v, e = r.service.Payload(ctx)
	}
	if e != nil {
		status, p := core.AsProblem(e)
		writeJSON(w, q, status, p)
		return
	}
	writeJSON(w, q, 200, v)
}
func dispatchModelCatalog(next http.Handler, r *modelCatalogRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if r != nil && modelCatalogHandles(q) {
			r.ServeHTTP(w, q)
			return
		}
		next.ServeHTTP(w, q)
	})
}

// Bind through the existing mountFeatures closure to retain auth→scratch order.
var modelCatalogRoutes = []authRoute{{path: "/api/v1/providers/models", methods: []string{"GET", "HEAD"}}, {path: "/api/v1/providers/models/refresh", methods: []string{"POST"}}}
