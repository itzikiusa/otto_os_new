package daemon

import (
	"context"
	"net/http"
	"otto/internal/auth"
)

// Source protected routing is auth -> scratch -> feature -> method/extractors.
// Resolve only the shared identity here; the existing leaf resolver still owns
// MCP/read-only/share/feature order. Reuse the context instead of authenticating
// twice or putting a new authority in front of the API-client owner.
func apiClientAuthScratch(tokens *auth.Repo, next http.Handler) http.Handler {
	resolve := memoryHTTPResolve(tokens)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, e := resolve(r)
		if e != nil {
			WriteProblem(w, e)
			return
		}
		if !scratchPathAllowed(r.URL.EscapedPath()) {
			w.WriteHeader(404)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), resolvedFeatureKey{}, a)))
	})
}
