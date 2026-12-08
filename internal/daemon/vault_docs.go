package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"otto/internal/vaultdocs"
)

// The HTTP owner fences authentication, extraction and blocking bodies before
// the domain owner joins turns/persisters; Store, Manager and Vault are borrowed.
type vaultDocsRuntime struct {
	service *vaultdocs.Service
	http    *borrowedHTTP
	handles interface{ Handles(*http.Request) bool }
}

func composeVaultDocs(ctx context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, options vaultdocs.Options) (*vaultDocsRuntime, error) {
	if store == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || options.Store != store || options.Vault == nil || options.Vault.Store() == nil || options.Vault.Store().Pool() != store {
		return nil, errors.New("Vault docs composition requires actual shared state, authentication and Vault")
	}
	dir, err := ownedStateDirectory(ctx, store)
	if err != nil {
		return nil, err
	}
	if err = refuseValidationOnly(dir); err != nil {
		return nil, err
	}
	// No turn is admitted until interrupted rows and owned orphan drafts have
	// been classified. Recovery never starts/replays a provider session.
	if err = vaultdocs.NewRepository(store).RecoverInterrupted(ctx, options.Vault); err != nil {
		return nil, err
	}
	service, err := vaultdocs.New(ctx, options)
	if err != nil {
		return nil, err
	}
	resolve := memoryHTTPResolve(tokens)
	leaf, err := vaultdocs.NewHTTP(vaultdocs.NewHTTPOptions{Service: service, Resolve: resolve, Guard: func(r *http.Request, a auth.Context, pattern string) error {
		if !agentpolicy.ReadOnlyRouteAllowed(r.Method, pattern) {
			return policy.managedWrite(r, a)
		}
		return nil
	}})
	if err != nil {
		service.Close()
		return nil, err
	}
	handles, ok := leaf.(interface{ Handles(*http.Request) bool })
	if !ok {
		service.Close()
		return nil, errors.New("Vault docs HTTP missing actual route matching")
	}
	guarded := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, e := resolve(r)
		if e != nil {
			WriteProblem(w, e)
			return
		}
		// Source outer auth then scratch precedes MCP/share/feature policy, even
		// on unsupported methods and encoded workspace identifiers.
		if !scratchPathAllowed(r.URL.EscapedPath()) {
			w.WriteHeader(404)
			return
		}
		leaf.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), resolvedFeatureKey{}, a)))
	})
	owned, err := newBorrowedHTTP(ctx, guarded)
	if err != nil {
		service.Close()
		return nil, err
	}
	return &vaultDocsRuntime{service: service, http: owned, handles: handles}, nil
}
func (r *vaultDocsRuntime) Close() {
	if r != nil {
		r.http.Close()
		r.service.Close()
	}
}
func dispatchVaultDocs(next http.Handler, runtime *vaultDocsRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if pattern := vaultdocs.MatchedTemplate(r.URL.EscapedPath()); runtime != nil && pattern != "" {
			telemetryrequest.SelectedRoute(r, pattern)
			runtime.http.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
