package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/canvas"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/improve"
	"otto/internal/issues"
	"otto/internal/mcp/caller"
	"otto/internal/meta"
	"otto/internal/product"
	"otto/internal/producthttp"
	"otto/internal/productrepo"
	"otto/internal/providerresolve"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/swarmrepo"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type productHostOptions struct {
	Plugins        *spa.FirstPartyPluginUI
	Environment    []string
	SessionTempDir *string
	Canvas         *canvas.Repo
	Swarm          *swarmrepo.Repository
	Improvement    *improve.Engine
	Repository     *productrepo.Repository
	Issues         *issues.Repository
	Secrets        secrets.SecretStore
	Manager        *sessionmanager.Manager
	Turns          *agentrun.Service
	Library        *contextengine.Library
	Providers      *meta.Registry
	Usage          *usageRuntime
	Memory         *memoryRuntime
	Home, TempDir  string
	DataDir        string

	transcriptAttempt productTranscriptAttempt
}

// productRuntime owns admitted HTTP callbacks, managed Product jobs and accepted
// publications. Its dependencies are borrowed. Root must close all Product
// borrowers before this owner, and join this owner before releasing dependencies.
type productRuntime struct {
	swarmDiscovery  *producthttp.SwarmDiscoveryHandler
	httpAdmitted    bool
	bus             *events.Bus
	manager         *sessionmanager.Manager
	repo            *productrepo.Repository
	service         *product.Service
	agents          *product.AgentHost
	runtime         *product.Runtime
	launcher        *product.Launcher
	refinement      *product.Refinement
	discoveryChat   *product.DiscoveryChat
	mockupAssist    *product.MockupAssist
	blender         *product.BlenderService
	memory          *product.ProductMemory
	providers       *providerresolve.Resolver
	leaf            *producthttp.Handler
	resolve         func(*http.Request) (auth.Context, error)
	ctx             context.Context
	cancel          context.CancelFunc
	mu              sync.Mutex
	closed          bool
	requests        sync.WaitGroup
	shutdown        sync.Once
	httpDone        chan struct{}
	closeGateOnce   sync.Once
	closeGate       chan struct{}
	closeComplete   atomic.Bool
	closeDiagnostic error
}

func composeProduct(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, bus *events.Bus, o productHostOptions) (*productRuntime, error) {
	if (o.Canvas != nil && !o.Canvas.UsesStore(store)) || (o.Improvement != nil && (!o.Improvement.UsesStore(store) || !o.Improvement.UsesEvents(bus))) || (o.Swarm != nil && !o.Swarm.UsesStore(store)) || parent == nil || store == nil || store.Reader == nil || store.Writer == nil || !tokens.UsesStore(store) || policy.store != store || !policy.grants.UsesStore(store) || bus == nil || !o.Repository.UsesStore(store) || !o.Issues.UsesStore(store) || o.Secrets == nil || !o.Manager.DependenciesMatch(store, bus) || !o.Manager.UsesProviders(o.Providers) || !o.Turns.UsesManager(o.Manager) || o.Library == nil || !o.Memory.available(store) || o.Usage == nil || o.Usage.ctx == nil || o.Usage.ctx.Err() != nil || o.Usage.engine == nil || !o.Usage.budgets.UsesStore(store) {
		return nil, errors.New("Product composition requires actual same selected repository, Issues, credentials, manager, Turns, providers, usage, Memory and lifetime")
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
	service, e := product.NewService(o.Repository, o.Issues, o.Secrets)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	var runtime *product.Runtime
	var blender *product.BlenderService
	fail := func(cause error) (*productRuntime, error) {
		cancel()
		var blenderErr, runtimeErr error
		if blender != nil {
			blenderErr = blender.Close(context.Background())
		}
		if blenderErr != nil {
			return nil, errors.Join(cause, blenderErr)
		}
		if runtime != nil {
			runtimeErr = runtime.Close(context.Background())
		}
		return nil, errors.Join(cause, runtimeErr, service.Close(context.Background()))
	}
	agents, e := product.NewAgentHost(product.AgentHostOptions{Store: store, Repository: o.Repository, Manager: o.Manager, Turns: o.Turns, Events: bus})
	if e != nil {
		return fail(e)
	}
	runtime, e = product.NewRuntime(product.RuntimeOptions{Service: service, Host: agents, Library: o.Library, Home: o.Home, TempDir: o.TempDir})
	if e != nil {
		return fail(e)
	}
	memory, e := product.NewProductMemory(o.Memory.service)
	if e != nil {
		return fail(e)
	}
	providers, e := providerresolve.New(store, o.Providers)
	if e != nil {
		return fail(e)
	}
	launcher, e := product.NewLauncher(product.LauncherOptions{SessionTempDir: o.SessionTempDir, Store: store, Service: service, Runtime: runtime, Budgets: o.Usage.budgets, Home: o.Home, TempDir: o.TempDir})
	if e != nil {
		return fail(e)
	}
	attachmentsRoot, scratchRoot := "", ""
	if o.DataDir != "" {
		attachmentsRoot = product.AttachmentStorageRoot(o.DataDir)
		scratchRoot = product.MockupAssistStorageRoot(o.DataDir)
	}
	deleter, e := product.NewStoryDeleter(product.DeletionOptions{Store: store, Repository: o.Repository, Runtime: runtime, Attachments: o.Repository, AttachmentsRoot: attachmentsRoot, MockupScratchRoot: scratchRoot})
	if e != nil {
		return fail(e)
	}
	var media *product.MediaService
	if o.DataDir != "" {
		media, e = product.NewMediaService(product.MediaOptions{Store: store, Repository: o.Repository, Events: bus, DataDir: o.DataDir})
		if e != nil {
			return fail(e)
		}
	}
	var refinement *product.Refinement
	if o.DataDir != "" && o.Swarm != nil {
		refinement, e = product.NewRefinement(product.RefinementOptions{Runtime: runtime, Providers: providers, Registry: o.Providers, Swarm: o.Swarm, DataDir: o.DataDir})
		if e != nil {
			return fail(e)
		}
	}
	var discoveryChat *product.DiscoveryChat
	if o.DataDir != "" && o.Canvas != nil {
		discoveryChat, e = product.NewDiscoveryChat(product.DiscoveryChatOptions{Runtime: runtime, Providers: providers, Registry: o.Providers, Canvas: o.Canvas, DataDir: o.DataDir})
		if e != nil {
			return fail(e)
		}
	}
	var mockupAssist *product.MockupAssist
	if media != nil {
		mockupAssist, e = product.NewMockupAssist(product.MockupAssistOptions{Runtime: runtime, Media: media, Providers: providers, Registry: o.Providers})
		if e != nil {
			return fail(e)
		}
	}
	if media != nil {
		// The actual native executor stays lazy: constructing the host never
		// probes or launches Blender, including background-disabled boot.
		environment := append([]string{}, o.Environment...)
		toolRoots, err := product.CaptureBlenderToolRoots(environment)
		if err != nil {
			return fail(err)
		}
		executor, err := product.NewBlenderOSExecutor(product.BlenderOSOptions{Environment: environment, TempDir: o.TempDir})
		if err != nil {
			return fail(err)
		}
		blender, e = product.NewBlenderService(product.BlenderOptions{ToolRoots: &toolRoots, Store: store, Repository: o.Repository, Events: bus, DataDir: o.DataDir, Lifecycle: parent, Paths: product.CaptureBlenderPaths(environment), Executor: executor})
		if e != nil {
			return fail(e)
		}
	}
	resolve := productHTTPResolve(tokens)
	lookup := lookupEnvFrom(o.Environment)
	countTranscript := installedProductTranscriptCounter(ctx, o.Plugins, lookup, o.TempDir, o.transcriptAttempt)
	countTranscriptBatch := installedProductTranscriptBatchCounter(ctx, o.Plugins, lookup, o.TempDir, o.transcriptAttempt)
	leaf, e := producthttp.New(producthttp.Options{CountMatches: countTranscript, CountBatchMatches: countTranscriptBatch, Memory: memory, Canvas: o.Canvas, Home: o.Home, TempDir: o.TempDir, Store: store, Swarm: o.Swarm, Repository: o.Repository, Service: service, Launcher: launcher, Deleter: deleter, Media: media, Improvement: o.Improvement, Refinement: refinement, DiscoveryChat: discoveryChat, MockupAssist: mockupAssist, Blender: blender, Resolve: resolve, Guard: productHTTPGuard(policy)})
	if e != nil {
		return fail(e)
	}
	return &productRuntime{bus: bus, manager: o.Manager, repo: o.Repository, service: service, agents: agents, runtime: runtime, launcher: launcher, refinement: refinement, discoveryChat: discoveryChat, mockupAssist: mockupAssist, blender: blender, memory: memory, providers: providers, leaf: leaf, resolve: resolve, ctx: ctx, cancel: cancel, httpDone: make(chan struct{})}, nil
}
func productHTTPResolve(tokens *auth.Repo) func(*http.Request) (auth.Context, error) {
	return func(r *http.Request) (auth.Context, error) {
		a, ok := r.Context().Value(resolvedFeatureKey{}).(auth.Context)
		if !ok {
			var e error
			a, e = awsFullAuthContext(tokens)(r)
			if e != nil {
				return a, e
			}
		}
		if a.EffectiveUser.ID == "" {
			return a, core.Error{Kind: core.Unauthorized}
		}
		human := caller.IsHuman(a)
		read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
		*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
		return a, nil
	}
}
func productHTTPGuard(policy authRoutePolicy) func(*http.Request, auth.Context, string) error {
	return func(r *http.Request, a auth.Context, pattern string) error {
		if a.MCPOnly {
			return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}
		if !agentpolicy.ReadOnlyRouteAllowed(r.Method, pattern) {
			if e := policy.managedWrite(r, a); e != nil {
				return e
			}
		}
		if a.Scope != nil {
			if a.Scope.OTPPending {
				return forbidden("share requires email-OTP verification")
			}
			return forbidden("share token is scoped to a single session")
		}
		p := strings.TrimPrefix(pattern, "/api/v1")
		if p == "/sessions/{session_id}/attach-product" {
			return policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, access.Edit, "requires agents:edit")
		}
		if !strings.HasPrefix(p, "/product/") && !strings.HasPrefix(p, "/workspaces/{ws}/product/") {
			return forbidden("route not permitted")
		}
		need := access.Edit
		if r.Method == "GET" {
			need = access.View
		}
		return policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Product, need, "requires product:"+need.String())
	}
}
func (r *productRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: Product service shutting down"})
		return
	}
	r.requests.Add(1)
	r.httpAdmitted = true
	r.mu.Unlock()
	defer r.requests.Done()
	originalBody, originalWriter := request.Body, w
	ctx, cancel := context.WithCancel(request.Context())
	lifetimeDone, bodyDone := make(chan struct{}), make(chan struct{})
	stopLifetime := context.AfterFunc(r.ctx, func() { defer close(lifetimeDone); cancel() })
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
	// Source auth -> scratch -> feature ordering applies before handler extraction.
	if !scratchPathAllowed(request.URL.EscapedPath()) {
		if _, e := r.resolve(request); e != nil {
			status, p := core.AsProblem(e)
			writeJSON(w, request, status, p)
			return
		}
		w.WriteHeader(404)
		return
	}
	if r.swarmDiscovery != nil && producthttp.HandlesSwarmDiscovery(request.URL.EscapedPath()) {
		r.swarmDiscovery.ServeHTTP(w, request)
		return
	}
	r.leaf.ServeHTTP(w, request)
}

// CloseHTTP fences and joins only admitted HTTP work. Swarm borrows Product's
// domain while Product bridge HTTP borrows Swarm; root drains this phase before
// closing Swarm, then calls full Close after those domain borrowers join.
func (r *productRuntime) CloseHTTP(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.shutdown.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		go func() { r.requests.Wait(); close(r.httpDone) }()
	})
	var e error
	select {
	case <-r.httpDone:
	case <-ctx.Done():
		e = ctx.Err()
	}
	return e
}
func (r *productRuntime) ShutdownComplete() bool { return r == nil || r.closeComplete.Load() }
func (r *productRuntime) Close(ctx context.Context) error {
	if r == nil || r.closeComplete.Load() {
		return nil
	}
	r.closeGateOnce.Do(func() { r.closeGate = make(chan struct{}, 1) })
	select {
	case r.closeGate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-r.closeGate }()
	if r.closeComplete.Load() {
		return nil
	}
	e := r.CloseHTTP(ctx)
	if r.blender != nil {
		if e != nil {
			return e
		}
		if err := r.blender.Close(ctx); err != nil {
			if !r.blender.ShutdownComplete() {
				return err
			}
			r.mu.Lock()
			r.closeDiagnostic = errors.Join(r.closeDiagnostic, err)
			r.mu.Unlock()
		}
	}
	// Preserve legacy simultaneous job fencing, but do not issue an aggregate
	// receipt until every actual runtime/publication borrower has really joined.
	if err := errors.Join(e, r.runtime.Close(ctx), r.service.Close(ctx)); err != nil {
		return err
	}
	r.closeComplete.Store(true)
	r.mu.Lock()
	diagnostic := r.closeDiagnostic
	r.mu.Unlock()
	return diagnostic
}

func dispatchProduct(next http.Handler, owner *productRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if owner != nil && (producthttp.Handles(r.URL.EscapedPath()) || producthttp.HandlesSwarmDiscovery(r.URL.EscapedPath())) {
			owner.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
