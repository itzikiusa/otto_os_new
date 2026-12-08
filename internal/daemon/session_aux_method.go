package daemon

import (
	"github.com/gin-gonic/gin"
	"net/http"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"strings"
)

// Match only the four source auxiliary-read URI templates. A method fallback
// never decodes handler parameters, reads a body or looks up the target session.
func sessionAuxiliaryRoute(path string) (string, bool) {
	for _, tail := range []string{"files/browse", "files/read", "slash-commands", "network"} {
		if matchedRoute(path, "/api/v1/sessions/:id/"+tail) {
			return "/api/v1/sessions/{id}/" + tail, true
		}
	}
	return "", false
}
func sessionAuxiliaryHTTP(next http.Handler, tokens *auth.Repo, policy authRoutePolicy) http.Handler {
	resolve := memoryHTTPResolve(tokens)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pattern, found := sessionAuxiliaryRoute(r.URL.EscapedPath())
		if !found || r.Method == http.MethodGet || r.Method == http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		a, e := resolve(r)
		if e != nil {
			WriteProblem(w, e)
			return
		}
		if a.MCPOnly {
			WriteProblem(w, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
			return
		}
		if !agentpolicy.ReadOnlyRouteAllowed(r.Method, pattern) {
			if e = policy.managedWrite(r, a); e != nil {
				WriteProblem(w, e)
				return
			}
		}
		if strings.Contains(pattern, "/files/") && (a.ManagedSessionID != nil || a.MCPSessionID != nil) {
			WriteProblem(w, forbidden("an agent session credential cannot read host files"))
			return
		}
		if a.Scope != nil {
			message := "share token is scoped to a single session"
			if a.Scope.OTPPending {
				message = "share requires email-OTP verification"
			}
			WriteProblem(w, forbidden(message))
			return
		}
		feature, need := access.Agents, access.Edit
		if strings.HasSuffix(pattern, "/network") {
			feature = access.Connections
		}
		if strings.HasSuffix(pattern, "/slash-commands") {
			need = access.View
		}
		if e = policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, feature, need, "requires "+feature.String()+":"+need.String()); e != nil {
			WriteProblem(w, e)
			return
		}
		w.Header().Set("Allow", "GET,HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
	})
}

// Gin rebuilds the NoMethod chain from this scoped middleware even when later
// root composition installs its shared fallback. Supported leaves keep their
// existing route chain, and unrelated/public/self-authenticated paths pass on.
func installSessionAuxiliaryFallback(router *gin.Engine, owner *borrowedHTTP) {
	router.Use(func(c *gin.Context) {
		if _, ok := sessionAuxiliaryRoute(c.Request.URL.EscapedPath()); ok && c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			owner.ServeHTTP(c.Writer, c.Request)
			c.Abort()
			return
		}
		c.Next()
	})
}
