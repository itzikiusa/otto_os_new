package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"otto/internal/telemetryrequest"
	"sync"
	"time"

	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/mcp/caller"
	"otto/internal/secretshttp"
	"otto/internal/sessionmanager"
	"otto/internal/sharemanagement"
	"otto/internal/state"
)

type shareManagementHostOptions struct {
	Control      secretshttp.ManagedStore
	Transport    sharemanagement.TransportView
	BaseURL      string
	PrimaryLANIP func() net.IP
}
type shareManagementRuntime struct {
	service  *sharemanagement.Service
	handler  *sharemanagement.HTTPHandler
	secrets  http.Handler
	control  secretshttp.ManagedStore
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
}

func composeShareManagement(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, bus *events.Bus, automation *automationRuntime, options BootOptions, o shareManagementHostOptions) (r *shareManagementRuntime, err error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || manager == nil || bus == nil || !manager.DependenciesMatch(store, bus) || automation == nil || automation.ctx == nil || automation.ctx.Err() != nil || automation.delivery == nil || !automation.delivery.UsesStore(store) || nilAPIClientDependency(automation.secrets) || !automation.transports.Ready() {
		return nil, errors.New("share management requires actual same-state auth, policy, manager, events and shared automation credentials/transports")
	}
	if err = parent.Err(); err != nil {
		return nil, err
	}
	if o.Control != nil {
		admin, ok := o.Control.(*ownedCredentialAdmin)
		if !ok || admin == nil || automation.secrets != admin.owner {
			return nil, errors.New("secret administration requires the selected credential bundle's actual retained control")
		}
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	base := o.BaseURL
	if base == "" {
		base = options.apiOrigin
	}
	ctx, cancel := context.WithCancel(parent)
	r = &shareManagementRuntime{ctx: ctx, cancel: cancel, control: o.Control}
	defer func() {
		if err != nil {
			r.Close()
		}
	}()
	r.service, err = sharemanagement.New(sharemanagement.Options{Store: store, Manager: manager, Events: bus, Secrets: automation.secrets, Transports: automation.transports, Transport: o.Transport, BaseURL: base, PrimaryLANIP: o.PrimaryLANIP, Logger: options.Logger})
	if err != nil {
		return r, err
	}
	authenticate := awsFullAuthContext(tokens)
	resolve := func(q *http.Request) (auth.Context, error) {
		if a, ok := q.Context().Value(resolvedFeatureKey{}).(auth.Context); ok {
			return a, nil
		}
		return authenticate(q)
	}
	r.handler, err = sharemanagement.NewHTTP(sharemanagement.HTTPOptions{Lifecycle: ctx, Service: r.service, Resolve: resolve, Guard: func(q *http.Request, a auth.Context, template string) error {
		if !agentpolicy.ReadOnlyRouteAllowed(q.Method, template) {
			return policy.managedWrite(q, a)
		}
		return nil
	}})
	if err != nil {
		return r, err
	}
	r.secrets, err = secretshttp.New(secretshttp.Options{Resolve: func(q *http.Request) (auth.Context, error) {
		a, e := resolve(q)
		if e != nil {
			return a, e
		}
		if a.MCPOnly {
			return a, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}
		if !caller.IsHuman(a) {
			return a, forbidden("an agent session's credential cannot reveal or mint credentials — a person signed in to Otto must do this")
		}
		if e = policy.grants.CheckGlobal(q.Context(), a.EffectiveUser, access.Settings, access.Admin, "requires settings:admin"); e != nil {
			return a, e
		}
		return a, nil
	}, Control: func() secretshttp.ManagedStore { return r.control }, Audit: func(ctx context.Context, input secretshttp.AuditEntry) {
		raw, e := json.Marshal(input.Detail)
		if e == nil {
			detail := json.RawMessage(raw)
			_, e = audit.New(store).Insert(ctx, audit.NewAuditEntry{UserID: &input.UserID, Action: input.Action, Detail: &detail})
		}
		if e != nil && options.Logger != nil {
			options.Logger.Warn("audit insert failed (best-effort)", "action", input.Action, "error", e)
		}
	}})
	return r, err
}
func shareSecretsPath(q *http.Request) bool {
	switch q.URL.EscapedPath() {
	case "/api/v1/admin/secrets/status", "/api/v1/admin/secrets/secure", "/api/v1/admin/secrets/reset-store":
		return true
	}
	return false
}

// Existing secretshttp is synchronous. This owner joins the entire confirmed
// operation and cancellation callbacks before releasing borrowed dependencies.
func (r *shareManagementRuntime) serveSecrets(w http.ResponseWriter, q *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, q, 503, core.Problem{Code: "upstream", Message: "upstream: Share management shutting down"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(q.Context())
	body := q.Body
	ownerDone := make(chan struct{})
	stopOwner := context.AfterFunc(r.ctx, func() { defer close(ownerDone); cancel() })
	interrupted := make(chan struct{})
	stopBody := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		controller := http.NewResponseController(w)
		_ = controller.SetReadDeadline(time.Now())
		_ = controller.SetWriteDeadline(time.Now())
		if body != nil {
			_ = body.Close()
		}
	})
	defer func() {
		if !stopOwner() {
			<-ownerDone
		}
		if !stopBody() {
			<-interrupted
		}
		cancel()
	}()
	r.secrets.ServeHTTP(w, q.WithContext(ctx))
}
func (r *shareManagementRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		if r.handler != nil {
			r.handler.Close()
		}
		r.requests.Wait()
	})
}
func dispatchShareManagement(next http.Handler, r *shareManagementRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if r != nil {
			if r.handler != nil && r.handler.Handles(q) {
				r.handler.ServeHTTP(w, q)
				return
			}
			if r.secrets != nil && shareSecretsPath(q) {
				// shareSecretsPath accepts only the three fixed admin paths.
				telemetryrequest.SelectedRoute(q, q.URL.EscapedPath())
				r.serveSecrets(w, q)
				return
			}
		}
		next.ServeHTTP(w, q)
	})
}
