package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/processidentity"
	"otto/internal/sessionmanager"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/telemetry"
	"otto/internal/telemetrycollector"
	"otto/internal/telemetryhttp"
	"sync"
	"time"
)

type telemetryHostOptions struct {
	Mode      telemetrycollector.HostMode
	Inspector *processidentity.Inspector
	Headless  bool
	Home      string
}

// telemetryRuntime borrows the actual Usage owner/manager/bus/store/inspector.
// It owns only telemetry HTTP work and Service workers/collectors. A timeout
// retains reachable ownership; Usage must outlive a true ShutdownComplete.
type telemetryRuntime struct {
	service       *telemetrycollector.Service
	handler       http.Handler
	usage         *usageRuntime
	manager       *sessionmanager.Manager
	bus           *events.Bus
	inspector     *processidentity.Inspector
	ctx           context.Context
	cancel        context.CancelFunc
	mu            sync.Mutex
	closed        bool
	requests      sync.WaitGroup
	done          chan struct{}
	closeErr      error
	errorReported bool
}

func composeTelemetry(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, usage *usageRuntime, manager *sessionmanager.Manager, bus *events.Bus, o telemetryHostOptions) (*telemetryRuntime, error) {
	mode := o.Mode
	if mode == "" && o.Headless {
		mode = telemetrycollector.HostModeHeadless
	}
	if o.Headless && mode != telemetrycollector.HostModeHeadless {
		return nil, errors.New("conflicting telemetry host mode")
	}
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || policy.store != store || policy.grants == nil || usage == nil || usage.engine == nil || manager == nil || bus == nil || o.Inspector == nil || o.Home == "" || (mode != telemetrycollector.HostModeHeadless && mode != telemetrycollector.HostModeNativePending) {
		return nil, errors.New("telemetry composition requires actual lifetime, state, authentication, Usage owner, manager, bus, inspector, captured HOME and explicit headless or native-pending mode")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	if err = refuseValidationOnly(dir); err != nil {
		return nil, err
	}
	repo := settings.New(store)
	raw, err := repo.Get(parent, telemetryhttp.SettingKey)
	if err != nil {
		return nil, fmt.Errorf("read telemetry setting: %w", err)
	}
	cfg := telemetry.DefaultConfig()
	if raw != nil {
		if decoded, e := telemetry.DecodeConfig(raw); e == nil && decoded.Validate() == nil {
			cfg = decoded
		}
	}
	ctx, cancel := context.WithCancel(parent)
	r := &telemetryRuntime{usage: usage, manager: manager, bus: bus, inspector: o.Inspector, ctx: ctx, cancel: cancel}
	r.service, err = telemetrycollector.StartWithHost(ctx, usage.engine, dir, cfg, telemetrycollector.HostResources{Inspector: o.Inspector, Mode: mode})
	if err != nil {
		if r.service != nil {
			return r, err
		}
		cancel()
		return nil, err
	}
	r.handler, err = telemetryhttp.New(telemetryhttp.Options{Service: r.service, Settings: repo, Resolve: awsFullAuthContext(tokens), Guard: telemetryRequestGuard(policy)})
	if err != nil {
		return r, err
	}
	return r, nil
}
func telemetryRequestGuard(policy authRoutePolicy) func(*http.Request, auth.Context) error {
	return func(req *http.Request, a auth.Context) error {
		if a.MCPOnly {
			return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}
		human := a.ManagedSessionID == nil && a.MCPSessionID == nil && a.Scope == nil
		write := req.Method != "GET" && req.Method != "HEAD" && req.Method != "OPTIONS"
		*req = *req.WithContext(auth.WithRequestCredential(req.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && write}))
		if req.URL.EscapedPath() == "/api/v1/telemetry/config" && write && !human {
			return forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
		}
		if err := policy.managedWrite(req, a); err != nil {
			return err
		}
		if a.Scope != nil {
			if a.Scope.OTPPending {
				return forbidden("share requires email-OTP verification")
			}
			return forbidden("share token is scoped to a single session")
		}
		return policy.grants.CheckGlobal(req.Context(), a.EffectiveUser, access.Usage, access.Admin, "requires usage:admin")
	}
}
func (r *telemetryRuntime) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil || r.handler == nil {
		r.mu.Unlock()
		writeJSON(w, req, 503, core.Problem{Code: "upstream", Message: "upstream: Telemetry service shutting down"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	originalBody, originalWriter := req.Body, w
	ctx, cancel := context.WithCancel(req.Context())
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
	r.handler.ServeHTTP(w, req.WithContext(ctx))
}
func (r *telemetryRuntime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.done == nil {
		r.closed = true
		r.cancel()
		r.done = make(chan struct{})
		done := r.done
		go func() {
			r.requests.Wait()
			var err error
			if r.service != nil {
				err = r.service.Close(context.Background())
			}
			r.mu.Lock()
			r.closeErr = err
			r.mu.Unlock()
			close(done)
		}()
	}
	done := r.done
	r.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.errorReported && (r.service == nil || r.service.ShutdownComplete()) {
			return nil
		}
		r.errorReported = true
		return r.closeErr
	}
}
func (r *telemetryRuntime) ShutdownComplete() bool {
	if r == nil {
		return true
	}
	r.mu.Lock()
	done := r.done
	r.mu.Unlock()
	if done == nil {
		return false
	}
	select {
	case <-done:
		return r.service == nil || r.service.ShutdownComplete()
	default:
		return false
	}
}
func dispatchTelemetry(next http.Handler, runtime *telemetryRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil && telemetryhttp.Handles(r.URL.EscapedPath()) {
			runtime.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
