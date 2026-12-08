package daemon

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/mcp/caller"
	"otto/internal/proof"
	"otto/internal/proofhttp"
	"otto/internal/secrets"
	"otto/internal/state"
)

// proofRuntime owns only HTTP admission/cancellation. Concrete Proof and Legacy
// borrow the same Store/Bus/Memory/Secrets; close all producers before Memory.
type proofRuntime struct {
	service         *proof.Service
	legacy          *proof.LegacyService
	prHost          *proof.Service
	memory          *memoryRuntime
	leaf            *proofhttp.Handler
	ctx             context.Context
	cancel          context.CancelFunc
	mu              sync.Mutex
	closed          bool
	requests        sync.WaitGroup
	once            sync.Once
	maintenanceDone chan struct{}
}

func composeProof(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, bus *events.Bus, credentials secrets.SecretStore, memoryOwner *memoryRuntime) (*proofRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || !tokens.UsesStore(store) || policy.store != store || !policy.grants.UsesStore(store) || bus == nil || nilAPIClientDependency(credentials) || !memoryOwner.available(store) {
		return nil, errors.New("Proof composition requires actual lifetime, same owned state, authentication, policy, events, secrets and shared Memory owner")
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
	service, err := proof.New(proof.Options{Store: store, Events: bus, MediaDirectory: filepath.Join(dir, "proof-media")})
	if err != nil {
		return nil, err
	}
	legacy, err := proof.NewLegacy(proof.LegacyOptions{Store: store, Events: bus, Memory: memoryOwner.service})
	if err != nil {
		return nil, err
	}
	if !service.UsesStore(store) {
		return nil, errors.New("Git proof host requires the same actual state store")
	}
	prHost := service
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
		human := caller.IsHuman(actor)
		read := request.Method == "GET" || request.Method == "HEAD" || request.Method == "OPTIONS"
		*request = *request.WithContext(auth.WithRequestCredential(request.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
		return actor, nil
	}
	guard := func(request *http.Request, actor auth.Context, pattern string) error {
		if actor.MCPOnly {
			return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}
		if err := policy.managedWrite(request, actor); err != nil {
			return err
		}
		if actor.Scope != nil {
			if actor.Scope.OTPPending {
				return forbidden("share requires email-OTP verification")
			}
			return forbidden("share token is scoped to a single session")
		}
		feature, need, ok := proofFeaturePolicy(request.Method, pattern)
		if !ok {
			return forbidden("route not permitted")
		}
		return policy.grants.CheckGlobal(request.Context(), actor.EffectiveUser, feature, need, "requires "+feature.String()+":"+need.String())
	}
	leaf, err := proofhttp.New(proofhttp.Options{Store: store, Service: service, Legacy: legacy, Secrets: credentials, Resolve: resolve, Guard: guard})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	r := &proofRuntime{service: service, legacy: legacy, prHost: prHost, memory: memoryOwner, leaf: leaf, ctx: ctx, cancel: cancel, maintenanceDone: make(chan struct{})}
	go func() {
		defer close(r.maintenanceDone)
		runProofMediaMaintenance(ctx, service.Repository(), waitProofMediaMaintenance)
	}()
	return r, nil
}

func proofFeaturePolicy(method, pattern string) (access.Feature, access.Capability, bool) {
	p := strings.TrimPrefix(pattern, "/api/v1")
	if p == "/reviews/{review_id}/proof-pack" || p == "/reviews/{review_id}/proof-pack/export" {
		if method == "GET" {
			return access.Git, access.View, true
		}
		return access.Git, access.Edit, true
	}
	switch p {
	case "/workspaces/{id}/proof-packs", "/proof-packs/{id}", "/repos/{id}/proof-config":
		if method == "GET" {
			return access.ProofPack, access.View, true
		}
		return access.ProofPack, access.Edit, true
	case "/workspaces/{id}/proof-summary", "/proof-artifacts/{id}/content", "/proof-packs/{id}/snapshots", "/proof-snapshots/{id}", "/proof-packs/{id}/report", "/proof-artifacts/{id}/blob":
		return access.ProofPack, access.View, true
	case "/workspaces/{id}/proof-packs/archive-sessions":
		return access.ProofPack, access.Admin, true
	case "/proof-packs/{id}/artifacts", "/proof-packs/{id}/assemble", "/proof-packs/{id}/waive", "/proof-artifacts/{id}", "/proof-packs/{id}/snapshot", "/proof-packs/{id}/media", "/proof-packs/{id}/evidence/api", "/proof-packs/{id}/evidence/db", "/proof-packs/{id}/evidence/kafka", "/proof-packs/{id}/pr-check", "/proof-packs/{id}/ci-refresh":
		return access.ProofPack, access.Edit, true
	}
	return "", access.View, false
}

type proofHeadWriter struct{ http.ResponseWriter }

func (proofHeadWriter) Write(data []byte) (int, error) { return len(data), nil }
func (w proofHeadWriter) Unwrap() http.ResponseWriter  { return w.ResponseWriter }

func (r *proofRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: Proof service shutting down"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	originalBody, originalWriter := request.Body, w
	ctx, cancel := context.WithCancel(request.Context())
	lifetimeDone := make(chan struct{})
	stopLife := context.AfterFunc(r.ctx, func() { defer close(lifetimeDone); cancel() })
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
		if !stopLife() {
			<-lifetimeDone
		}
		if !stopBody() {
			<-bodyDone
		}
		cancel()
	}()
	if request.Method == "HEAD" {
		w = proofHeadWriter{w}
	}
	r.leaf.ServeHTTP(w, request.WithContext(ctx))
}
func (r *proofRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		r.requests.Wait()
		<-r.maintenanceDone
	})
	return nil
}
func dispatchProof(next http.Handler, runtime *proofRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil && runtime.leaf.Handles(r) {
			runtime.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
