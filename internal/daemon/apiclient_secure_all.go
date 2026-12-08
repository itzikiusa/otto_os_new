package daemon

import (
	"context"
	"net/http"
	"otto/internal/apiclient"
	"otto/internal/apiclienthttp"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/secrets"
	"otto/internal/state"
)

func composeAPIClientSecureAll(store *state.Store, tokens *auth.Repo, resolve func(*http.Request) (auth.Context, error), policy apiClientHostPolicy, repo *apiclient.Repository, bus *events.Bus, secretStore secrets.SecretStore) (http.Handler, error) {
	leaf, e := apiclienthttp.NewSecureAll(apiclienthttp.Options{Store: store, Secrets: secretStore, Events: bus, Resolve: resolve, Policy: policy}, repo)
	if e != nil {
		return nil, e
	}
	outerResolve := memoryHTTPResolve(tokens)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, e := outerResolve(r)
		if e != nil {
			WriteProblem(w, e)
			return
		}
		if !scratchPathAllowed(r.URL.EscapedPath()) {
			w.WriteHeader(404)
			return
		}
		leaf.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), resolvedFeatureKey{}, a)))
	}), nil
}
