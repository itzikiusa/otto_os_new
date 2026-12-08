package daemon

// Source boot authority: frozen1f otto-server/src/boot/{ctx,build,tasks}.rs,
// self_call.rs and ui_bridge.rs. This leaf composes their real Go services; root
// owns main/application/events/approval-hook activation. The external CLI's real
// main dispatch is separately verified by reports/local/mcp-server-actual-process.json:
// missing-token1/no DB, initialize+notification+ping0, broken-pipe1 (not SIGPIPE),
// default SIGTERM-15. The historical cmd/ottod run() test seam still rejects the
// helper; it is not the actual main dispatch and is not helper activation proof.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/mcp"
	"otto/internal/mcp/agentrefs"
	"otto/internal/mcp/ottoserver"
	"otto/internal/mcp/selfcall"
	"otto/internal/mcp/uibridge"
	"otto/internal/mcphttp"
	"otto/internal/mcprepo"
	"otto/internal/netguard"
	"otto/internal/repodirectory"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmcp"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/sourcehttp"
	"otto/internal/state"
)

// MCP session material must be composed before Manager.Options.MCP/Auth. It is
// not activated here: root must first verify the actual mcp-tools CLI consumer.
// In a desktop process os.Executable is the desktop, not the helper-capable
// daemon. ToolsBinary is an explicit trusted finished daemon artifact supplied
// by root, not a PATH/current-executable discovery or filename trust heuristic.
type mcpSessionOptions struct {
	Home, BaseURL, ToolsBinary, TempDir string
	Environment                         []string
	DisableInstalledMCP                 bool
}

func composeMCPSession(parent context.Context, store *state.Store, tokens *auth.Repo, credentials secrets.SecretStore, options mcpSessionOptions) (*sessionmcp.Service, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || nilMCPDependency(credentials) || !filepath.IsAbs(options.Home) || !filepath.IsAbs(options.TempDir) || !filepath.IsAbs(options.ToolsBinary) || options.Environment == nil {
		return nil, errors.New("session MCP composition requires actual state/auth/secrets, captured absolute HOME/temp, environment and explicit trusted daemon executable")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if err := validateMCPOrigin(options.BaseURL); err != nil {
		return nil, err
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	if err = refuseValidationOnly(dir); err != nil {
		return nil, err
	}
	// Capture one canonical generation once; later current-link changes cannot
	// redirect this service's new helper launches to an unrelated desktop or mix
	// versions. Artifact capability/provenance verification remains root-owned.
	binary, err := filepath.EvalSymlinks(options.ToolsBinary)
	if err != nil {
		return nil, fmt.Errorf("MCP daemon executable: %w", err)
	}
	info, err := os.Stat(binary)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return nil, errors.New("MCP daemon executable must be an explicit executable regular file")
	}
	lookup := capturedMCPLookup(options.Environment, options.Home)
	launchers := sessionmcp.NewLaunchers(sessionmcp.LauncherOptions{TempDir: options.TempDir, LookupEnv: lookup, Executable: func() (string, error) { return binary, nil }})
	var providers sessionmcp.ServerSource
	if mcp.ProviderTransportCompiled && !options.DisableInstalledMCP {
		providers = mcprepo.NewEnabledProvider(mcprepo.NewLegacy(store), credentials)
	}
	return sessionmcp.New(parent, sessionmcp.Options{Repo: sessionsrepo.New(store), Auth: tokens, Settings: settings.New(store), Servers: providers, Launchers: launchers, ToolsBinary: binary, BaseURL: options.BaseURL})
}

// Root creates UIBridge before its authenticated events socket, with the actual
// boot identity and successful Manager.RestoreAll checkpoint callback; this same
// pointer must be supplied here. No constant/nil recovery result is invented.
// Guard is the independently source-aware host route policy, never allow-all or
// a second token authority. Repositories and Artifacts are actual shared DAOs.
type mcpHostOptions struct {
	Home, BaseURL, Version string
	// GitBinary is an optional root-selected trusted executable; never a request field.
	GitBinary       string
	NeutralGit      bool
	Environment     []string
	UIBridge        *uibridge.Bridge
	AgentPolicy     *agentpolicy.Service
	Repositories    *repodirectory.Resolver
	Artifacts       *designhall.Store
	LegacyLaunchers *sessionmcp.Launchers
	Guard           mcphttp.RequestGuard
	// Scoped test/composition clock; nil retains real approval waiting.
	ApprovalWaitClock      ottoserver.ApprovalWaitClock
	ProjectProviderCatalog func(context.Context, []byte) ([]byte, bool)
	PrepareProviderCatalog func()
	DisableInstalledMCP    bool
}

type mcpRuntime struct {
	service    *mcp.Service
	outward    *ottoserver.Runtime
	bridge     *uibridge.Bridge
	ui         *uibridge.RunService
	references *agentrefs.Service
	cache      *selfcall.Cache
	closeHTTP  func()
	management *mcphttp.Handler
	legacy     *mcphttp.Handler
	control    *mcphttp.OutwardHandler
	uiHTTP     *mcphttp.UIHandler
	refsHTTP   http.Handler
	ctx        context.Context
	cancel     context.CancelFunc
	stopWatch  func()
	background sync.WaitGroup
	mu         sync.Mutex
	closed     bool
	requests   sync.WaitGroup
	once       sync.Once
}

func nilMCPDependency(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	return (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) && v.IsNil()
}

func validateMCPOrigin(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return errors.New("MCP host requires the actual bound loopback HTTP origin")
	}
	ip := net.ParseIP(u.Hostname())
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if ip == nil || !ip.IsLoopback() || err != nil || port == 0 {
		return errors.New("MCP host requires an explicit allocated loopback port")
	}
	return nil
}

func capturedMCPLookup(environment []string, home string) func(string) (string, bool) {
	values := map[string]string{}
	for _, item := range environment {
		key, value, ok := strings.Cut(item, "=")
		if _, present := values[key]; ok && !present {
			values[key] = value
		}
	}
	values["HOME"] = home
	return func(key string) (string, bool) { value, ok := values[key]; return value, ok }
}

// mcpSourceHeaders retains reqwest's source defaults rather than inventing Go's
// User-Agent. The source workspace does not enable automatic gzip decoding.
type mcpSourceHeaders struct{ base http.RoundTripper }

func (t mcpSourceHeaders) RoundTrip(request *http.Request) (*http.Response, error) {
	clone := request.Clone(request.Context())
	if clone.Header == nil {
		clone.Header = make(http.Header)
	}
	if _, ok := clone.Header["Accept"]; !ok {
		clone.Header.Set("Accept", "*/*")
	}
	if _, ok := clone.Header["User-Agent"]; !ok {
		clone.Header["User-Agent"] = []string{""}
	}
	return t.base.RoundTrip(clone)
}

func newMCPHostClient(ctx context.Context, lookup func(string) (string, bool), idle, timeout time.Duration) (*http.Client, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	dialer := &net.Dialer{KeepAliveConfig: net.KeepAliveConfig{Enable: true, Idle: 15 * time.Second, Interval: 15 * time.Second, Count: 3}}
	transport := &http.Transport{Proxy: netguard.EnvironmentProxy(lookup), DialContext: dialer.DialContext, ForceAttemptHTTP2: true, DisableCompression: true}
	pool, err := sourcehttp.New(sourcehttp.ConnectionFactory(transport), sourcehttp.Options{IdleTimeout: idle})
	if err != nil {
		transport.CloseIdleConnections()
		return nil, nil, err
	}
	return &http.Client{Transport: mcpSourceHeaders{pool}, Timeout: timeout, CheckRedirect: netguard.SourceRedirectPolicy}, pool.CloseIdleConnections, nil
}

func composeMCP(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, bus *events.Bus, credentials secrets.SecretStore, options mcpHostOptions) (owned *mcpRuntime, err error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || policy.store != store || policy.grants == nil || manager == nil || bus == nil || nilMCPDependency(credentials) || !filepath.IsAbs(options.Home) || options.Environment == nil || options.Version == "" || options.UIBridge == nil || options.AgentPolicy == nil || options.Repositories == nil || options.Artifacts == nil || options.LegacyLaunchers == nil || options.Guard == nil {
		return nil, errors.New("MCP composition requires actual lifetime/state/auth/grants/secrets, manager/events, shared UI/agent policy/repositories/artifacts, captured HOME/environment, bound origin/version and independent route guard")
	}
	if err = parent.Err(); err != nil {
		return nil, err
	}
	if err = validateMCPOrigin(options.BaseURL); err != nil {
		return nil, err
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	if err = refuseValidationOnly(dir); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	r := &mcpRuntime{ctx: ctx, cancel: cancel, bridge: options.UIBridge}
	defer func() {
		if err != nil {
			r.Close()
		}
	}()
	options.DisableInstalledMCP = options.DisableInstalledMCP || !mcp.ProviderTransportCompiled
	if options.DisableInstalledMCP {
		options.ProjectProviderCatalog = nil
		options.PrepareProviderCatalog = nil
	}
	r.service, err = mcp.NewService(ctx, mcp.ServiceOptions{Store: store, Registry: mcprepo.NewRegistry(store), Tools: mcprepo.NewTools(store), Approvals: mcprepo.NewApprovals(store), Secrets: credentials, Policies: mcprepo.NewPolicies(store), Allowlist: mcprepo.NewAllowlist(store), CallLog: mcprepo.NewCallLog(store), ProjectProviderCatalog: options.ProjectProviderCatalog, DisableInstalledMCP: options.DisableInstalledMCP})
	if err != nil {
		return nil, err
	}
	r.cache, err = selfcall.New(ctx, selfcall.Options{Store: store, Auth: tokens})
	if err != nil {
		return nil, err
	}
	lookup := capturedMCPLookup(options.Environment, options.Home)
	client, closeHTTP, err := newMCPHostClient(ctx, lookup, time.Minute, 0)
	if err != nil {
		return nil, err
	}
	r.closeHTTP = closeHTTP
	r.references, err = agentrefs.NewService(agentrefs.Options{Cache: r.cache, Client: client, BaseURL: options.BaseURL, Sessions: manager})
	if err != nil {
		return nil, err
	}
	executor, err := selfcall.NewExecutor(selfcall.ExecutorOptions{Cache: r.cache, Client: client, BaseURL: options.BaseURL})
	if err != nil {
		return nil, err
	}
	r.ui, err = uibridge.NewRunService(uibridge.RunOptions{Bridge: r.bridge, Sessions: manager, Refs: r.references, Auth: tokens, Events: bus, BaseURL: options.BaseURL, NewHeadlessClient: func(timeout time.Duration) (*http.Client, func(), error) {
		return newMCPHostClient(ctx, lookup, 90*time.Second, timeout)
	}})
	if err != nil {
		return nil, err
	}
	r.outward, err = ottoserver.NewRuntime(ctx, ottoserver.RuntimeOptions{Store: store, Events: bus, Sessions: manager, AgentPolicy: options.AgentPolicy, References: r.references, UI: r.ui, SelfCalls: executor, Repositories: options.Repositories, Artifacts: options.Artifacts, ApprovalWaitClock: options.ApprovalWaitClock})
	if err != nil {
		return nil, err
	}
	resolve := func(request *http.Request) (auth.Context, error) {
		if a, ok := request.Context().Value(resolvedFeatureKey{}).(auth.Context); ok {
			return a, nil
		}
		return awsFullAuthContext(tokens)(request)
	}
	var capabilityGit mcphttp.CapabilityGitHost
	if options.NeutralGit {
		capabilityGit = mcphttp.NewNeutralCapabilityGitHost()
	} else {
		capabilityGit = newDaemonMCPCapabilityGitHost(ctx, store, options.GitBinary, options.Environment)
	}
	management := mcphttp.Options{Store: store, Service: r.service, Secrets: credentials, Resolve: resolve, Guard: options.Guard, DisableInstalledMCP: options.DisableInstalledMCP}
	legacy := management
	management.CapabilityGit = capabilityGit
	management.PrepareProviderCatalog = options.PrepareProviderCatalog
	management.OnWorkspaceScopeChanged = func() {
		// This notice is broadcast. Each client rechecks its own access.
		kind := string(access.MCPServer)
		_, _ = bus.Publish(events.ResourceAccessChanged{Kind: &kind})
	}
	r.management, err = mcphttp.New(management)
	if err != nil {
		return nil, err
	}
	r.legacy, err = mcphttp.NewLegacy(mcphttp.LegacyOptions{Options: legacy, Launchers: options.LegacyLaunchers})
	if err != nil {
		return nil, err
	}
	r.control, err = mcphttp.NewOutward(mcphttp.OutwardOptions{Store: store, Auth: tokens, Grants: policy.grants, Runtime: r.outward, Service: r.service, Sessions: manager, Events: bus, Resolve: resolve, Guard: options.Guard, Version: options.Version, DisableInstalledMCP: options.DisableInstalledMCP})
	if err != nil {
		return nil, err
	}
	r.uiHTTP, err = mcphttp.NewUI(mcphttp.UIOptions{Store: store, Grants: policy.grants, Bridge: r.bridge, Sessions: manager, Resolve: resolve, Guard: options.Guard})
	if err != nil {
		return nil, err
	}
	r.refsHTTP, err = mcphttp.NewReferences(mcphttp.ReferencesOptions{Service: r.references, Resolve: resolve, Guard: options.Guard})
	if err != nil {
		return nil, err
	}
	r.stopWatch, err = r.bridge.WatchSessionRemovals(ctx, bus)
	if err != nil {
		return nil, err
	}
	r.background.Add(1)
	go func() { defer r.background.Done(); r.healthLoop(settings.New(store)) }()
	return r, nil
}

// Source tasks.rs::spawn_mcp_health_sweep reads the setting before sleeping;
// disabled0 sleeps300s without a sweep, and malformed/non-u64 defaults300s.
func mcpHealthInterval(raw json.RawMessage) uint64 {
	var seconds uint64
	if len(raw) == 0 || json.Unmarshal(raw, &seconds) != nil || strings.TrimSpace(string(raw)) == "null" {
		return 300
	}
	return seconds
}

func (r *mcpRuntime) healthLoop(repo *settings.SettingsRepo) {
	for {
		raw, _ := repo.Get(r.ctx, "mcp_health_interval_secs")
		seconds := mcpHealthInterval(raw)
		disabled := seconds == 0
		if disabled {
			seconds = 300
		}
		// Preserve large u64 periods without wrapping a Go Duration negative.
		for seconds > 0 {
			chunk := min(seconds, uint64((1<<63-1)/int64(time.Second)))
			timer := time.NewTimer(time.Duration(chunk) * time.Second)
			select {
			case <-r.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			seconds -= chunk
		}
		if !disabled {
			r.service.HealthSweep(r.ctx)
		}
	}
}

func (r *mcpRuntime) handles(request *http.Request) bool {
	path := request.URL.EscapedPath()
	return r.management.Handles(request) || r.legacy.Handles(request) || r.control.Handles(request) || r.uiHTTP.Handles(request) || path == "/api/v1/refs/directory" || path == "/api/v1/refs/resolve"
}

func (r *mcpRuntime) serveHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, request, http.StatusServiceUnavailable, core.Problem{Code: "upstream", Message: "upstream: MCP service shutting down"})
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
		cancel()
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
	switch {
	case r.management.Handles(request):
		r.management.ServeHTTP(w, request)
	case r.legacy.Handles(request):
		r.legacy.ServeHTTP(w, request)
	case r.control.Handles(request):
		r.control.ServeHTTP(w, request)
	case r.uiHTTP.Handles(request):
		r.uiHTTP.ServeHTTP(w, request)
	default:
		r.refsHTTP.ServeHTTP(w, request)
	}
}

// Close fences/cancels/joins HTTP, source background loops and owned runtimes
// before draining/revoking self-call credentials and closing HTTP pools. The
// manager, event sockets/bridge, bus, secrets, shared policy/DAOs and store remain
// borrowed. The pre-manager session service must outlive manager teardown.
func (r *mcpRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		r.requests.Wait()
		r.background.Wait()
		if r.stopWatch != nil {
			r.stopWatch()
		}
		if r.outward != nil {
			r.outward.Close()
		}
		if r.service != nil {
			r.service.Close()
		}
		if r.cache != nil {
			r.cache.Close()
		}
		if r.closeHTTP != nil {
			r.closeHTTP()
		}
	})
}

func dispatchMCP(next http.Handler, runtime *mcpRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if runtime.handles(request) {
			runtime.serveHTTP(w, request)
			return
		}
		next.ServeHTTP(w, request)
	})
}
