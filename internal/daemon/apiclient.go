package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/telemetryrequest"
	"reflect"
	"sync"
	"time"

	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/apiclient/postmansync"
	"otto/internal/apiclient/scripts"
	"otto/internal/apiclienthttp"
	"otto/internal/apiclientstream"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/netguard"
	"otto/internal/secrets"
	"otto/internal/state"
)

// apiClientRuntime owns exactly one real executor, lent unchanged to workflow
// api_run. It owns HTTP admission and outbound client/cache lifetimes. Store,
// SecretStore, authentication, Guard and events remain borrowed. Workflow must
// stop first; Close also fences/cancels/joins any outstanding borrowed sends.
type apiClientRuntime struct {
	repo             *apiclient.Repository
	bus              *events.Bus
	automations      *apiclient.AutomationEngine
	tunnels          *apiclient.Tunnels
	scripts          *scripts.ConfinedRunner
	executor         *apiclient.Executor
	persistentWorker *apiclienthttp.PersistentPackageWorkerSession
	postman          *postmansync.Service
	postmanHTTP      http.Handler
	stream           *apiclientstream.Handler
	handler          http.Handler
	secureAllHTTP    http.Handler
	edition          apiClientEdition
	disabledHTTP     http.Handler
	ctx              context.Context
	cancel           context.CancelFunc
	admission        sync.Mutex
	closing          bool
	requests         sync.WaitGroup
	once             sync.Once
	closeErr         error
}
type apiClientHostPolicy struct {
	grants *access.GrantsRepo
	roles  *access.RoleChecker
}

func (p apiClientHostPolicy) Authorize(request *http.Request, actor auth.Context, _ string) error {
	capability := access.Edit
	// Source policy_for uses GET alone for the feature rung. This does not
	// alter the separate HEAD-safe read-only or handler workspace-role axes.
	if request.Method == "GET" {
		capability = access.View
	}
	return p.grants.CheckGlobal(request.Context(), actor.EffectiveUser, access.ApiClient, capability, "requires api_client:"+capability.String())
}
func (p apiClientHostPolicy) Workspace(ctx context.Context, actor auth.Context, id string, minimum auth.Role) error {
	return p.roles.Check(ctx, actor.EffectiveUser, id, minimum)
}
func nilAPIClientDependency(value any) bool {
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
func composeAPIClient(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, bus *events.Bus, secretStore secrets.SecretStore, guard *netguard.Guard, execution ...apiClientExecutionOptions) (owned *apiClientRuntime, err error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || policy.store != store || policy.grants == nil || bus == nil || nilAPIClientDependency(secretStore) || guard == nil {
		return nil, errors.New("API-client composition requires actual lifetime, owned state, authentication, policy, events, secrets and shared netguard")
	}
	if err = parent.Err(); err != nil {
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
	r := &apiClientRuntime{ctx: ctx, cancel: cancel, repo: apiclient.NewRepository(store), bus: bus}
	defer func() {
		if err != nil {
			_ = r.Close()
		}
	}()
	var openAPIExporter func(context.Context, apiclient.Collection, []apiclient.Request) (map[string]any, error)
	var curlImporter func(context.Context, string) (apiclient.ParsedCurl, error)
	var explicitEdition *apiClientEdition
	var lookupEnv func(string) (string, bool)
	if len(execution) == 1 {
		openAPIExporter = execution[0].OpenAPIExporter
		curlImporter = execution[0].CurlImporter
		explicitEdition = execution[0].Edition
		lookupEnv = execution[0].LookupEnv
	}
	r.edition = resolveAPIClientEditionWithEnv(explicitEdition, lookupEnv)
	if len(execution) == 1 && execution[0].PersistentWorker != nil {
		if r.edition.Enabled {
			r.persistentWorker = execution[0].PersistentWorker
		} else {
			_ = execution[0].PersistentWorker.Close()
		}
	}
	err = r.composeExecution(store, secretStore, guard, execution)
	if err != nil {
		return nil, err
	}
	resolve := func(request *http.Request) (auth.Context, error) {
		actor, ok := request.Context().Value(resolvedFeatureKey{}).(auth.Context)
		if !ok {
			var err error
			actor, err = awsFullAuthContext(tokens)(request)
			if err != nil {
				return actor, err
			}
		}
		if actor.EffectiveUser.ID == "" {
			return actor, core.Error{Kind: core.Unauthorized}
		}
		human := actor.ManagedSessionID == nil && actor.MCPSessionID == nil && !actor.MCPInternal && !actor.MCPOnly && actor.Scope == nil
		read := request.Method == "GET" || request.Method == "HEAD" || request.Method == "OPTIONS"
		*request = *request.WithContext(auth.WithRequestCredential(request.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
		// Source feature_guard order is MCP -> credential class -> read-only ->
		// share -> feature. These API-client REST routes carry no credential tag.
		// Put the managed-session lookup here, not in the later feature callback;
		// the leaf's existing share refusal must precede the feature grant check.
		if actor.MCPOnly {
			return actor, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}
		if err := policy.managedWrite(request, actor); err != nil {
			return actor, err
		}
		return actor, nil
	}
	roles := access.NewRoleChecker(store)
	hostPolicy := apiClientHostPolicy{grants: policy.grants, roles: roles}
	r.disabledHTTP = newAPIClientDisabledHandler(tokens, policy, resolve, hostPolicy)
	if !r.edition.Enabled {
		return r, nil
	}
	r.stream, err = apiclientstream.New(apiclientstream.Options{Store: store, Executor: r.executor, Authenticator: tokens, Roles: roles, Grants: policy.grants})
	if err != nil {
		return nil, err
	}
	r.handler, err = apiclienthttp.New(apiclienthttp.Options{Store: store, Secrets: secretStore, Events: bus, Resolve: resolve, Policy: apiClientHostPolicy{grants: policy.grants, roles: roles}, Executor: r.executor, Automations: r.automations, OpenAPIExporter: openAPIExporter, CurlImporter: curlImporter})
	if err != nil {
		return nil, err
	}
	r.secureAllHTTP, err = composeAPIClientSecureAll(store, tokens, resolve, apiClientHostPolicy{grants: policy.grants, roles: roles}, r.repo, bus, secretStore)
	if err != nil {
		return nil, err
	}
	r.handler = apiClientAuthScratch(tokens, r.handler)
	r.postman, err = postmansync.New(postmansync.Options{Context: r.ctx, Store: store, Repository: r.repo, Secrets: secretStore})
	if err != nil {
		return nil, err
	}
	r.postmanHTTP, err = apiclienthttp.NewPostman(apiclienthttp.PostmanOptions{Store: store, Repository: r.repo, Service: r.postman, Resolve: resolve, Policy: apiClientHostPolicy{grants: policy.grants, roles: roles}})
	if err != nil {
		return nil, err
	}
	return r, nil
}

type apiClientHeadWriter struct{ http.ResponseWriter }

func (apiClientHeadWriter) Write(data []byte) (int, error) { return len(data), nil }
func (w apiClientHeadWriter) Unwrap() http.ResponseWriter  { return w.ResponseWriter }
func (r *apiClientRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.admission.Lock()
	if r.closing || r.ctx.Err() != nil {
		r.admission.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: API-client service shutting down"})
		return
	}
	r.requests.Add(1)
	r.admission.Unlock()
	defer r.requests.Done()
	originalBody, originalWriter := request.Body, w
	ctx, cancel := context.WithCancel(request.Context())
	joined := make(chan struct{})
	stopLifetime := context.AfterFunc(r.ctx, func() { defer close(joined); cancel() })
	interrupted := make(chan struct{})
	stopBody := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		_ = http.NewResponseController(originalWriter).SetReadDeadline(time.Now())
		_ = http.NewResponseController(originalWriter).SetWriteDeadline(time.Now())
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stopLifetime() {
			<-joined
		}
		if !stopBody() {
			<-interrupted
		}
		cancel()
	}()
	if request.URL.EscapedPath() == "/ws/api-client/stream" {
		telemetryrequest.SelectedRoute(request, "/ws/api-client/stream")
	}
	if !r.edition.Enabled {
		if request.Method == "HEAD" {
			w = apiClientHeadWriter{w}
		}
		r.disabledHTTP.ServeHTTP(w, request.WithContext(ctx))
		return
	}
	// Source streaming performs its own subprotocol auth before REST resolution.
	// Keep it inside the original request lifetime and outer host/CORS layers.
	if request.URL.EscapedPath() == "/ws/api-client/stream" {
		r.stream.ServeHTTP(w, request.WithContext(ctx))
		return
	}
	if apiclienthttp.HandlesSecureAll(request.URL.EscapedPath()) {
		r.secureAllHTTP.ServeHTTP(w, request.WithContext(ctx))
		return
	}
	if request.Method == "HEAD" {
		w = apiClientHeadWriter{w}
	}
	// Both handlers stay inside this original-body/write admission owner. The
	// fixed-origin Postman service borrows this exact repository and credential
	// policy; returned documents still belong to the frontend import pipeline.
	if apiclienthttp.HandlesPostman(request.URL.EscapedPath()) {
		r.postmanHTTP.ServeHTTP(w, request.WithContext(ctx))
		return
	}
	r.handler.ServeHTTP(w, request.WithContext(ctx))
}
func (r *apiClientRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		r.admission.Lock()
		r.closing = true
		r.cancel()
		r.admission.Unlock()
		// Hijacked sockets are owned by the stream handler, not net/http.
		// Cancel/join them before waiting for the encompassing HTTP admission.
		if r.stream != nil {
			r.stream.Close()
		}
		r.requests.Wait()
		if r.postman != nil {
			r.closeErr = errors.Join(r.closeErr, r.postman.Close(context.Background()))
		}
		if r.automations != nil {
			r.closeErr = errors.Join(r.closeErr, r.automations.Close())
		}
		if r.executor != nil {
			r.closeErr = errors.Join(r.closeErr, r.executor.Close())
		}
		if r.persistentWorker != nil {
			r.closeErr = errors.Join(r.closeErr, r.persistentWorker.Close())
		}
		if r.tunnels != nil {
			r.closeErr = errors.Join(r.closeErr, r.tunnels.Close())
		}
		if r.scripts != nil {
			r.closeErr = errors.Join(r.closeErr, r.scripts.Close())
		}
	})
	return r.closeErr
}
func dispatchAPIClient(next http.Handler, runtime *apiClientRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if runtime != nil && (request.URL.EscapedPath() == "/ws/api-client/stream" || apiclienthttp.HandlesHTTP(request.URL.EscapedPath()) || apiclienthttp.HandlesSecureAll(request.URL.EscapedPath()) || apiclienthttp.HandlesPostman(request.URL.EscapedPath())) {
			if pattern := apiclienthttp.MatchedTemplate(request.URL.EscapedPath()); pattern != "" {
				telemetryrequest.SelectedRoute(request, pattern)
			} else if pattern := apiclienthttp.SecureAllTemplate(request.URL.EscapedPath()); pattern != "" {
				telemetryrequest.SelectedRoute(request, pattern)
			}
			runtime.ServeHTTP(w, request)
			return
		}
		next.ServeHTTP(w, request)
	})
}
