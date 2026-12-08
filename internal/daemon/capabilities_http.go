package daemon

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/mcp/caller"
)

func capabilityRoute(path string) bool {
	return path == "/api/v1/capabilities" || path == "/api/v1/support-bundle"
}
func mountCapabilities(router *gin.Engine, service *capabilityService, tokens *auth.Repo, policy authRoutePolicy) gin.HandlerFunc {
	resolve := awsFullAuthContext(tokens)
	handler := func(c *gin.Context) {
		r := c.Request
		a, e := resolve(r)
		if e != nil {
			WriteProblem(c.Writer, e)
			return
		}
		if a.MCPOnly {
			WriteProblem(c.Writer, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
			return
		}
		human := caller.IsHuman(a)
		write := r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS"
		r = r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && write}))
		if e = policy.managedWrite(r, a); e != nil {
			WriteProblem(c.Writer, e)
			return
		}
		if a.Scope != nil {
			detail := "share token is scoped to a single session"
			if a.Scope.OTPPending {
				detail = "share requires email-OTP verification"
			}
			WriteProblem(c.Writer, forbidden(detail))
			return
		}
		if e = policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Settings, access.Admin, "requires settings:admin"); e != nil {
			WriteProblem(c.Writer, e)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			c.Header("Allow", "GET,HEAD")
			c.Status(405)
			c.Writer.WriteHeaderNow()
			return
		}
		if !auth.RootAuthority(r.Context(), a.EffectiveUser) {
			WriteProblem(c.Writer, auth.RootRefusal(r.Context()))
			return
		}
		if r.URL.EscapedPath() == "/api/v1/capabilities" {
			data, e := service.Capabilities(r.Context())
			if e != nil {
				WriteProblem(c.Writer, e)
				return
			}
			writeJSON(c.Writer, r, 200, data)
			return
		}
		data, e := service.SupportBundle(r.Context())
		if e != nil {
			WriteProblem(c.Writer, e)
			return
		}
		writeJSON(c.Writer, r, 200, data)
	}
	for _, path := range []string{"/api/v1/capabilities", "/api/v1/support-bundle"} {
		router.GET(path, handler)
		router.HEAD(path, handler)
	}
	return handler
}
