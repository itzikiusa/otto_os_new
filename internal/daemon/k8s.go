package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/k8s"
	"otto/internal/k8shttp"
	"otto/internal/pty"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/usage"
	"otto/internal/workspaces"
)

// k8sHostOptions selects OS implementations without replacing state, secrets,
// authentication or policy. Nil implementations retain source production defaults.
type k8sHostOptions struct {
	Home                 string
	Environment          []string
	Executor             k8s.Executor
	Locator              *k8s.ToolLocator
	Logger               *slog.Logger
	DiscoveryPackages    *spa.FirstPartyPluginUI
	MonitorEventPackages *spa.FirstPartyPluginUI
	projectionAttempt    k8sProjectionAttempt
}

// k8sRuntime borrows the one Usage engine, Store, manager and bus. Its children
// and accepted HTTP work must join before any of those borrowed owners close.
type k8sRuntime struct {
	engine     *usage.Engine
	handler    http.Handler
	clusters   *k8s.ClusterService
	gateways   *k8s.ListGateways
	podHTTP    *k8s.PodHTTPService
	supervisor k8sMonitorSupervisor
	tempDir    string
	ctx        context.Context
	cancel     context.CancelFunc
	admission  sync.Mutex
	closing    bool
	requests   sync.WaitGroup
	once       sync.Once
	closeErr   error
	done       chan struct{}
}

type k8sMonitorSupervisor interface{ Close() }

type k8sMonitorOptions struct {
	Registry               k8shttp.RegistryOptions
	Engine                 *usage.Engine
	Events                 *events.Bus
	Proxy                  k8s.ProxyOptions
	Environment            []string
	Warn                   func(error)
	PrepareEventProjection k8s.PrepareMonitorEventProjection
}

type k8sMonitorRoutes struct {
	flights k8shttp.ReadFlights
	cluster http.Handler
	fleet   http.Handler
	start   func(context.Context) (k8sMonitorSupervisor, error)
}

func k8sManagerSpawn(store *state.Store, manager *sessionmanager.Manager) k8s.CommandSpawner {
	repo := workspaces.New(store)
	return func(ctx context.Context, workspaceID, userID, provider string, spec pty.CommandSpec, title string, meta json.RawMessage) (sessionmodel.Session, error) {
		workspace, e := repo.Get(ctx, workspaceID)
		if e != nil {
			return sessionmodel.Session{}, e
		}
		return manager.Create(ctx, workspace, userID, sessionmanager.CreateRequest{Kind: sessionmodel.Connection, Provider: &provider, Title: &title, Meta: meta}, &spec)
	}
}

func composeK8s(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, bus *events.Bus, secretStore secrets.SecretStore, engine *usage.Engine, options k8sHostOptions) (owned *k8sRuntime, err error) {
	if parent == nil || store == nil || tokens == nil || policy.store != store || policy.grants == nil || manager == nil || bus == nil || secretStore == nil || engine == nil || options.Home == "" {
		return nil, errors.New("Kubernetes composition requires actual lifetime, state, auth, policy, manager, events, secrets, Usage engine and captured HOME")
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	if err = refuseValidationOnly(dir); err != nil {
		return nil, err
	}
	env := options.Environment
	if env == nil {
		env = awsSourceEnvironment(options.Home)
	} else {
		env = append([]string{}, env...)
	}
	// Snapshot the supplied environment. Explicit empty values remain present;
	// no later process lookup can introduce a current-cluster/AWS configuration.
	lookup := func(key string) (string, bool) {
		for i := len(env) - 1; i >= 0; i-- {
			if name, value, ok := strings.Cut(env[i], "="); ok && name == key {
				return value, true
			}
		}
		return "", false
	}
	executor := options.Executor
	if executor == nil {
		executor = k8s.OSExecutor{Environment: env}
	}
	locator := k8s.ToolLocator{Home: &options.Home}
	if options.Locator != nil {
		locator = *options.Locator
		if locator.Home == nil {
			locator.Home = &options.Home
		}
		if locator.Path != nil {
			path := *locator.Path
			locator.Path = &path
		}
		if locator.SystemBins != nil {
			locator.SystemBins = append([]string{}, locator.SystemBins...)
		}
	}
	// Match child execution to the same captured PATH instead of consulting a
	// later process environment during a status/install request.
	if locator.Path == nil {
		path, present := lookup("PATH")
		if !present {
			// ToolLocator uses nil for live environment lookup and empty for the
			// source empty-PATH/current-directory case. A guaranteed non-directory
			// yields no PATH candidate while retaining its normal fallback locations.
			path = os.DevNull
		}
		locator.Path = &path
	}
	if locator.Home != nil {
		home := *locator.Home
		locator.Home = &home
	}
	logger := options.Logger
	if logger == nil {
		logger = slog.Default()
	}
	warn := func(e error) { logger.Warn("Kubernetes monitor operation failed", "error", e) }
	ctx, cancel := context.WithCancel(parent)
	r := &k8sRuntime{ctx: ctx, cancel: cancel, engine: engine, done: make(chan struct{})}
	defer func() {
		if err != nil {
			_ = r.Close()
		}
	}()
	r.tempDir, err = os.MkdirTemp("", "otto-k8s-")
	if err != nil {
		return nil, err
	}
	proxy := k8s.ProxyOptions{TempDir: r.tempDir, Environment: env, LookupEnv: lookup, Home: &options.Home}
	lists := k8s.NewListCache()
	beginAttempt := options.projectionAttempt
	if beginAttempt == nil {
		beginAttempt = beginK8sProjectionAttempt
	}
	r.gateways = k8s.NewListGateways(proxy)
	r.podHTTP = k8s.NewPodHTTP(proxy)
	purge := func(ctx context.Context, id string) error {
		if !engine.Available() {
			return nil
		}
		var joined error
		for _, sql := range k8s.MonitorPurgeSQL(id, nil) {
			if e := engine.Exec(ctx, sql); e != nil {
				warn(e)
				joined = errors.Join(joined, e)
			}
		}
		return joined
	}
	r.clusters, err = k8s.NewClusterService(k8s.ClusterServiceOptions{Store: store, Secrets: secretStore, Events: bus, DataDir: dir, Executor: executor, Locator: locator, LookupEnv: lookup, Home: &options.Home, Spawner: k8sManagerSpawn(store, manager), ProjectDiscovery: selectedK8sDiscoveryProjector(options.DiscoveryPackages, r.tempDir, beginAttempt), PurgeMonitor: purge, ForgetPodHTTP: func(_ context.Context, id string) { r.podHTTP.Forget(id) }})
	if err != nil {
		return nil, err
	}
	registry := k8shttp.RegistryOptions{Options: k8shttp.Options{Resolve: awsFullAuthContext(tokens), Policy: k8shttp.NewPolicy(store, func(req *http.Request, a auth.Context, _ string) error { return policy.managedWrite(req, a) })}, Store: store, Clusters: r.clusters}
	monitoring, err := composeK8sMonitoring(k8sMonitorOptions{Registry: registry, Engine: engine, Events: bus, Proxy: proxy, Environment: env, Warn: warn, PrepareEventProjection: selectedK8sMonitorEventProjector(options.MonitorEventPackages, r.tempDir, beginAttempt)})
	if err != nil {
		return nil, err
	}
	r.handler, err = k8shttp.New(k8shttp.CompositionOptions{RegistryOptions: registry, Lists: lists, Gateways: r.gateways, DashboardCache: monitoring.flights, Monitor: monitoring.cluster, Fleet: monitoring.fleet, PodHTTP: r.podHTTP, LogRunner: k8s.LogRunner{Environment: env}})
	if err != nil {
		return nil, err
	}
	if monitoring.start != nil {
		r.supervisor, err = monitoring.start(ctx)
		if err != nil {
			return nil, err
		}
	}
	return r, nil
}

func (r *k8sRuntime) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.admission.Lock()
	if r.closing || r.ctx.Err() != nil {
		r.admission.Unlock()
		writeJSON(w, req, 503, core.Problem{Code: "upstream", Message: "upstream: Kubernetes service shutting down"})
		return
	}
	r.requests.Add(1)
	r.admission.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(req.Context())
	interrupted := make(chan struct{})
	stop := context.AfterFunc(r.ctx, func() {
		defer close(interrupted)
		cancel()
		_ = http.NewResponseController(w).SetReadDeadline(time.Now())
		if req.Body != nil {
			_ = req.Body.Close()
		}
	})
	defer func() {
		if !stop() {
			<-interrupted
		}
		cancel()
	}()
	r.handler.ServeHTTP(w, req.WithContext(ctx))
}
func (r *k8sRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		r.admission.Lock()
		r.closing = true
		r.admission.Unlock()
		r.cancel()
		if r.supervisor != nil {
			r.supervisor.Close()
		}
		r.requests.Wait()
		if r.podHTTP != nil {
			r.podHTTP.Close()
		}
		if r.gateways != nil {
			r.gateways.Close()
		}
		if r.clusters != nil {
			r.clusters.Close()
		}
		if r.tempDir != "" {
			r.closeErr = os.RemoveAll(r.tempDir)
		}
		close(r.done)
	})
	<-r.done
	return r.closeErr
}
func dispatchK8s(next http.Handler, owner *k8sRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if owner != nil && k8shttp.Handles(r.URL.EscapedPath()) {
			owner.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
