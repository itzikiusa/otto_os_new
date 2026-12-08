package daemon

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/usage"
	"otto/internal/usage/budget"
	"otto/internal/usage/tailer"
	"otto/internal/usagehttp"
	"otto/internal/workspaces"
)

// usageHostOptions carries captured host facts rather than discovering HOME or
// environment while composing a fixture. Production supplies the source roots
// and leaves OS adapters unset; tests explicitly supply private adapters.
type usageHostOptions struct {
	Home, APIOrigin   string
	Roots             transcript.RootsEnv
	GrokHome, AGYData *string
	Engine            usage.EngineOptions
	WatchFactory      tailer.WatchFactory
	Clock             usage.RuntimeClock
	SamplerFactory    func() (usage.RuntimeSampler, error)
}

// usageRuntime owns HTTP admission and the usage supervisors/engine. The Store,
// manager, bus and auth repository are borrowed and must outlive Close. Other
// Engine borrowers (telemetry/K8s) must join before this owner is closed.
type usageRuntime struct {
	engine    *usage.Engine
	runtime   *usage.Runtime
	budgets   *budget.Service
	handler   http.Handler
	origin    string
	cancel    context.CancelFunc
	ctx       context.Context
	admission sync.Mutex
	closing   bool
	requests  sync.WaitGroup
	once      sync.Once
	done      chan struct{}
	closeErr  error
}

func usageOrigin(raw string) error {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || u.Host == "" {
		return errors.New("usage requires the captured bound loopback HTTP origin")
	}
	host, port, e := net.SplitHostPort(u.Host)
	if e != nil {
		return errors.New("usage requires the captured bound loopback HTTP origin")
	}
	n, e := strconv.ParseUint(port, 10, 16)
	if e != nil || n == 0 {
		return errors.New("usage requires the captured bound loopback HTTP origin")
	}
	ip := net.ParseIP(host)
	if !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
		return errors.New("usage requires the captured bound loopback HTTP origin")
	}
	return nil
}

// composeUsage does not mount itself or select a profile. The caller must have
// obtained this Store under Server.Run's adoption/profile-lock checks already.
// The duplicate validation-marker check protects direct composition callers.
func composeUsage(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, bus *events.Bus, options usageHostOptions) (owned *usageRuntime, err error) {
	if parent == nil || store == nil || tokens == nil || policy.store != store || policy.grants == nil || manager == nil || bus == nil || options.Home == "" {
		return nil, errors.New("usage composition requires actual lifetime, state, auth, policy, manager, events and captured HOME")
	}
	if err = usageOrigin(options.APIOrigin); err != nil {
		return nil, err
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	if err = refuseValidationOnly(dir); err != nil {
		return nil, err
	}
	config, err := usage.LoadHostConfig(parent, settings.New(store))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	r := &usageRuntime{ctx: ctx, cancel: cancel, origin: options.APIOrigin, done: make(chan struct{})}
	defer func() {
		if err != nil {
			_ = r.Close()
		}
	}()
	engineOptions := options.Engine
	if engineOptions.ManagedState == nil {
		engineOptions.ManagedState = usage.NewSettingsManagedState(settings.New(store))
	}
	// Install must use this host's captured HOME, including isolated acceptance
	// profiles, rather than rediscovering the launching user's global HOME.
	if engineOptions.Installer == nil {
		engineOptions.Installer = &usage.InstallOptions{}
	}
	installerOptions := *engineOptions.Installer
	if installerOptions.Home == nil {
		capturedHome := options.Home
		installerOptions.Home = func() (string, error) { return capturedHome, nil }
	}
	engineOptions.Installer = &installerOptions
	r.engine = usage.StartEngine(ctx, config, dir, engineOptions)
	r.budgets, err = budget.New(store, r.engine)
	if err != nil {
		return nil, err
	}
	r.runtime, err = usage.StartRuntime(ctx, usage.RuntimeOptions{Engine: r.engine, Sessions: sessionsrepo.New(store), Manager: manager, Events: bus, Budgets: r.budgets, Tailer: usage.TailerOptions{Home: options.Home, RootsEnv: options.Roots, GrokHome: options.GrokHome, AGYData: options.AGYData, WatchFactory: options.WatchFactory}, Clock: options.Clock, SamplerFactory: options.SamplerFactory})
	if err != nil {
		return nil, err
	}
	resolve := func(request *http.Request) (auth.Context, error) {
		header := request.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return tokens.Authenticate(request.Context(), header[7:])
	}
	r.handler, err = usagehttp.New(usagehttp.Options{Engine: r.engine, Settings: settings.New(store), Sessions: sessionsrepo.New(store), Workspaces: workspaces.New(store), Manager: manager, Budgets: r.budgets, Resolve: resolve, Policy: usagehttp.NewPolicy(store, usageRequestGuard(policy))})
	if err != nil {
		return nil, err
	}
	return r, nil
}

// usageRequestGuard reproduces only the source global guards for the known
// usage paths. Feature grants/role/resource checks remain usagehttp's actual
// shared repositories; RootAuthority remains a separate handler check.
func usageRequestGuard(policy authRoutePolicy) usagehttp.RequestGuard {
	return func(r *http.Request, a auth.Context, pattern string) error {
		if a.MCPOnly {
			return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}
		human := a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
		admin := pattern == "/api/v1/usage/config" || pattern == "/api/v1/usage/install" || pattern == "/api/v1/usage/budgets" && r.Method != "GET" && r.Method != "HEAD"
		if admin && !human {
			return forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
		}
		// None of the source usage POSTs is a read-only POST allow-list member.
		if err := policy.managedWrite(r, a); err != nil {
			return err
		}
		if a.Scope != nil {
			if a.Scope.OTPPending {
				return forbidden("share requires email-OTP verification")
			}
			return forbidden("share token is scoped to a single session")
		}
		return nil
	}
}

func (r *usageRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.admission.Lock()
	if r.closing || r.ctx.Err() != nil {
		r.admission.Unlock()
		writeJSON(w, request, http.StatusServiceUnavailable, core.Problem{Code: "upstream", Message: "upstream: usage service shutting down"})
		return
	}
	r.requests.Add(1)
	r.admission.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(request.Context())
	// Own accepted extraction too: context cancellation alone cannot release a
	// blocked Body.Read. Interrupt its original transport before Body.Close,
	// and keep admission until this callback has released all its resources.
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
func (r *usageRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		r.admission.Lock()
		r.closing = true
		r.admission.Unlock()
		r.cancel()
		r.requests.Wait()
		if r.runtime != nil {
			r.closeErr = r.runtime.Close()
		} else if r.engine != nil {
			r.closeErr = r.engine.Close()
		}
		close(r.done)
	})
	<-r.done
	return r.closeErr
}

// Handles preserves method rejection inside usagehttp, including paths outside
// /usage (session/workspace totals and bearer-exempt token ingestion). The raw
// escaped path is used so encoded slashes stay within captured IDs.
func usageHandles(request *http.Request) bool {
	p, ok := strings.CutPrefix(request.URL.EscapedPath(), "/api/v1/")
	if !ok {
		return false
	}
	switch p {
	case "usage/status", "usage/summary", "usage/by-kind", "usage/report", "usage/metrics", "usage/attribution", "usage/budgets", "usage/config", "usage/install", "usage/forecast", "usage/ccusage-check", "ingest/usage":
		return true
	}
	parts := strings.Split(p, "/")
	return len(parts) == 3 && parts[0] == "sessions" && parts[1] != "" && parts[2] == "usage" || len(parts) == 4 && parts[0] == "workspaces" && parts[1] != "" && parts[2] == "sessions" && parts[3] == "usage"
}
func dispatchUsage(next http.Handler, owner *usageRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if owner != nil && usageHandles(r) {
			owner.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
