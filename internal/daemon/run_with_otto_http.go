package daemon

import (
	"context"
	"net/http"
	"strings"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mcp/caller"
)

func runHostResolve(tokens *auth.Repo) func(*http.Request) (auth.Context, error) {
	authenticate := awsFullAuthContext(tokens)
	return func(q *http.Request) (auth.Context, error) {
		if a, ok := q.Context().Value(resolvedFeatureKey{}).(auth.Context); ok {
			return a, nil
		}
		return authenticate(q)
	}
}
func runHostGuard(policy authRoutePolicy) func(*http.Request, auth.Context, string) error {
	return func(q *http.Request, a auth.Context, pattern string) error {
		if a.MCPOnly {
			return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}
		write := q.Method != "GET" && q.Method != "HEAD" && q.Method != "OPTIONS"
		human := caller.IsHuman(a)
		if write && pattern == "/api/v1/runs/{id}/approve" && !human {
			return forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
		}
		if e := policy.managedWrite(q, a); e != nil {
			return e
		}
		if a.Scope != nil {
			detail := "share token is scoped to a single session"
			if a.Scope.OTPPending {
				detail = "share requires email-OTP verification"
			}
			return forbidden(detail)
		}
		*q = *q.WithContext(auth.WithRequestCredential(q.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && write}))
		level := access.Edit
		// Source feature_guard tests GET only for the workspace list; its automatic
		// HEAD therefore requires Edit. Flat get/events and detect are always View.
		if pattern == "/api/v1/runs/{id}" || strings.HasSuffix(pattern, "/events") || strings.HasSuffix(pattern, "/detect") || pattern == "/api/v1/workspaces/{wid}/runs" && q.Method == "GET" {
			level = access.View
		}
		return policy.grants.CheckGlobal(q.Context(), a.EffectiveUser, access.RunWithOtto, level, "requires run_with_otto:"+level.String())
	}
}
func (r *runRuntime) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	leaf := http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		// Keep source router method rejection ahead of bearer authentication.
		if !r.handler.AllowsMethod(q) {
			r.handler.ServeHTTP(w, q)
			return
		}
		a, e := r.handlerAuth(q)
		if e != nil {
			writeRunHostProblem(w, q, e)
			return
		}
		if !scratchPathAllowed(q.URL.EscapedPath()) {
			w.WriteHeader(404)
			return
		}
		r.handler.ServeHTTP(w, q.WithContext(context.WithValue(q.Context(), resolvedFeatureKey{}, a)))
	})
	r.serve(w, q, leaf)
}

// Original writer and body are retained before downstream HEAD/extraction
// wrappers. Both cancellation callbacks are joined before releasing admission.
func (r *runRuntime) serve(w http.ResponseWriter, q *http.Request, next http.Handler) {
	r.admission.Lock()
	if r.closed || !r.started || r.ctx.Err() != nil {
		r.admission.Unlock()
		writeJSON(w, q, 503, core.Problem{Code: "upstream", Message: "upstream: Run With Otto service not running"})
		return
	}
	r.requests.Add(1)
	r.admission.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(q.Context())
	lifeDone := make(chan struct{})
	stopLife := context.AfterFunc(r.ctx, func() { defer close(lifeDone); cancel() })
	originalBody, originalWriter := q.Body, w
	ioDone := make(chan struct{})
	stopIO := context.AfterFunc(ctx, func() {
		defer close(ioDone)
		c := http.NewResponseController(originalWriter)
		_ = c.SetReadDeadline(time.Now())
		_ = c.SetWriteDeadline(time.Now())
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stopLife() {
			<-lifeDone
		}
		if !stopIO() {
			<-ioDone
		}
		cancel()
	}()
	next.ServeHTTP(w, q.WithContext(ctx))
}
func writeRunHostProblem(w http.ResponseWriter, q *http.Request, e error) {
	status, problem := core.AsProblem(e)
	writeJSON(w, q, status, problem)
}
