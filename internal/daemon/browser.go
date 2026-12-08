package daemon

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"reflect"
	"sync"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/browser"
	"otto/internal/browserhttp"
	"otto/internal/browserlive"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/netguard"
	"otto/internal/secrets"
	"otto/internal/sqlast"
	"otto/internal/state"
)

// All discovery inputs are captured by the composition root. A configured
// binary is authoritative even outside a workspace; no workspace fence applies.
// Nil FixedBins retains source defaults, while an explicit empty slice disables
// those paths for private fixtures. Parser and Guard are borrowed exact objects.
type browserHostOptions struct {
	Home             string
	Environment      []string
	FixedBins        []string
	ConfiguredBinary *string
	Parser           sqlast.HTMLParser
	Guard            *netguard.Guard
	Live             browserhttp.LiveCloser
	PlanTabPatch     browserhttp.TabPatchPlanner
	ProjectHistory   browserlive.HistoryControlsProjector
}

// browserRuntime owns its engine handle/cache and HTTP admission. It borrows the
// shared parser (database.syntax), Store, token repository, SecretStore and bus.
// Close this runtime before closing any borrowed owner, especially the parser.
type browserRuntime struct {
	reader    *browser.EngineHandle
	full      *browserFullRuntime
	cache     *browser.PageCache
	routes    *browserhttp.Handler
	handler   http.Handler
	ctx       context.Context
	cancel    context.CancelFunc
	admission sync.Mutex
	closed    bool
	requests  sync.WaitGroup
	closeMu   sync.Mutex
	joined    bool
}

type browserHostPolicy struct {
	policy authRoutePolicy
	roles  *access.RoleChecker
}

func (p browserHostPolicy) Authorize(request *http.Request, actor auth.Context, _ string) error {
	// ReaderRoutes owns MCP/Secret floors before this callback, share/OTP after it,
	// and the actual Browser grant after share admission. This callback is only
	// the source managed-session read-only check, not a second feature policy.
	return p.policy.managedWrite(request, actor)
}
func (p browserHostPolicy) Workspace(ctx context.Context, actor auth.Context, id string, minimum auth.Role) error {
	return p.roles.Check(ctx, actor.EffectiveUser, id, minimum)
}
func nilBrowserDependency(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}

func composeBrowser(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, bus *events.Bus, secretStore secrets.SecretStore, options browserHostOptions) (owned *browserRuntime, err error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || policy.store != store || policy.grants == nil || bus == nil || nilBrowserDependency(secretStore) || nilBrowserDependency(options.Parser) || options.Guard == nil || options.Home == "" || !filepath.IsAbs(options.Home) || options.Environment == nil {
		return nil, errors.New("browser composition requires actual lifetime, owned state, authentication, policy, events, secrets, shared parser/guard and captured HOME/environment")
	}
	if err = parent.Err(); err != nil {
		return nil, err
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	// No cache construction, discovery, process or SQL parser activation before
	// refusal. The caller already holds the owned profile's single-instance lock.
	if err = refuseValidationOnly(dir); err != nil {
		return nil, err
	}
	env := append([]string{}, options.Environment...)
	var fixed []string
	if options.FixedBins != nil {
		fixed = append([]string{}, options.FixedBins...)
	}
	var configured *string
	if options.ConfiguredBinary != nil {
		v := *options.ConfiguredBinary
		configured = &v
	}
	ctx, cancel := context.WithCancel(parent)
	r := &browserRuntime{ctx: ctx, cancel: cancel, cache: browser.NewPageCache()}
	defer func() {
		if err != nil {
			_ = r.Close()
		}
	}()
	// This is the actual lazy production selection path: the engine handle owns
	// discovery/start/restart and guarded fallback, not a permanently plain reader.
	r.reader, err = browser.NewEngineHandle(browser.EngineHandleOptions{ConfiguredBinary: configured, DataDir: dir, Parser: options.Parser, Guard: options.Guard, Cache: r.cache, Paths: browser.DiscoveryPaths{Home: options.Home, Env: env, FixedBins: fixed}})
	if err != nil {
		return nil, err
	}
	resolve := browserResolve(tokens)
	r.routes, err = browserhttp.NewReaderRoutes(browserhttp.Options{Store: store, Secrets: secretStore, Events: bus, Resolve: resolve, Policy: browserHostPolicy{policy: policy, roles: access.NewRoleChecker(store)}, Reader: r.reader, Parser: options.Parser, Guard: options.Guard, Live: options.Live, PlanTabPatch: options.PlanTabPatch})
	if err != nil {
		return nil, err
	}
	r.handler = r.routes
	return r, nil
}

func (r *browserRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.admission.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.admission.Unlock()
		writeJSON(w, request, http.StatusServiceUnavailable, core.Problem{Code: "upstream", Message: "upstream: browser service shutting down"})
		return
	}
	r.requests.Add(1)
	r.admission.Unlock()
	defer r.requests.Done()
	originalBody, originalWriter := request.Body, w
	ctx, cancel := context.WithCancel(request.Context())
	lifetimeDone := make(chan struct{})
	stopLifetime := context.AfterFunc(r.ctx, func() { defer close(lifetimeDone); cancel() })
	interrupted := make(chan struct{})
	stopBody := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		_ = http.NewResponseController(originalWriter).SetReadDeadline(time.Now())
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stopLifetime() {
			<-lifetimeDone
		}
		if !stopBody() {
			<-interrupted
		}
		cancel()
	}()
	r.handler.ServeHTTP(w, request.WithContext(ctx))
}

// Close permanently fences admission, while original owners survive a failed
// join for the next caller to retry. Successful joins alone make Close final.
func (r *browserRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.closeMu.Lock()
	defer r.closeMu.Unlock()
	if r.joined {
		return nil
	}
	r.admission.Lock()
	r.closed = true
	r.cancel()
	r.admission.Unlock()
	r.requests.Wait()
	if r.full != nil {
		if err := r.full.Close(); err != nil {
			return err
		}
	}
	if r.reader != nil {
		if err := r.reader.Close(); err != nil {
			return err
		}
	}
	r.joined = true
	return nil
}

// Dispatch only the leaf's exact implemented escaped shapes, for every method;
// method rejection and HEAD behavior remain the leaf's responsibility. Login,
// live, proxy and other unimplemented surfaces continue through the next router.
func dispatchBrowser(next http.Handler, runtime *browserRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if runtime != nil && runtime.handles(request) {
			runtime.ServeHTTP(w, request)
			return
		}
		next.ServeHTTP(w, request)
	})
}
