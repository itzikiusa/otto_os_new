package apiclienthttp

import (
	"errors"
	"net/http"
	"net/url"
	"otto/internal/apiclient"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"unicode/utf8"
)

// HandlesSecureAll claims exactly the source POST route, including its method
// fallback so authentication and feature policy precede a 405 response.
func SecureAllTemplate(path string) string {
	p := strings.Split(path, "/")
	if len(p) == 7 && p[1] == "api" && p[2] == "v1" && p[3] == "workspaces" && p[4] != "" && p[5] == "api-client" && p[6] == "secure-all" {
		return "/api/v1/workspaces/{wid}/api-client/secure-all"
	}
	return ""
}
func HandlesSecureAll(path string) bool { return SecureAllTemplate(path) != "" }

// The host wraps this in its original HTTP admission and auth -> scratch gate.
// No second executor, secret store, event bus or token authority is constructed.
func NewSecureAll(o Options, repo *apiclient.Repository) (http.Handler, error) {
	if o.Store == nil || repo == nil || !repo.UsesStore(o.Store) || o.Secrets == nil || o.Resolve == nil || o.Policy == nil || o.Events == nil {
		return nil, errors.New("secure-all requires actual shared API repository, secrets, events, authentication and policy")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !HandlesSecureAll(r.URL.EscapedPath()) {
			secureAllProblem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
			return
		}
		telemetryrequest.SelectedRoute(r, "/api/v1/workspaces/{wid}/api-client/secure-all")
		a, e := o.Resolve(r)
		if e != nil {
			secureAllProblem(w, r, e)
			return
		}
		if a.EffectiveUser.ID == "" {
			secureAllProblem(w, r, core.Error{Kind: core.Unauthorized})
			return
		}
		if a.MCPOnly {
			secureAllProblem(w, r, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"})
			return
		}
		if a.Scope != nil {
			detail := "share token is scoped to a single session"
			if a.Scope.OTPPending {
				detail = "share requires email-OTP verification"
			}
			secureAllProblem(w, r, core.Error{Kind: core.Forbidden, Detail: detail})
			return
		}
		pattern := "/api/v1/workspaces/{wid}/api-client/secure-all"
		if e = o.Policy.Authorize(r, a, pattern); e != nil {
			secureAllProblem(w, r, e)
			return
		}
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			w.WriteHeader(405)
			return
		}
		wid, e := url.PathUnescape(strings.Split(r.URL.EscapedPath(), "/")[4])
		if e != nil || !utf8.ValidString(wid) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `wid`")
			return
		}
		if e = o.Policy.Workspace(r.Context(), a, wid, auth.Editor); e != nil {
			secureAllProblem(w, r, e)
			return
		}
		counts, e := repo.SecureAll(r.Context(), wid, o.Secrets)
		if e != nil {
			secureAllProblem(w, r, e)
			return
		}
		if counts.RequestsSecured > 0 {
			_, _ = o.Events.Publish(events.ApiClientChanged{WorkspaceID: wid, Kind: "request"})
		}
		if counts.EnvironmentKeysSecured > 0 {
			_, _ = o.Events.Publish(events.ApiClientChanged{WorkspaceID: wid, Kind: "environment"})
		}
		secureAllJSON(w, r, 200, map[string]any{"requests_secured": counts.RequestsSecured, "env_keys_secured": counts.EnvironmentKeysSecured})
	}), nil
}
func secureAllProblem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	secureAllJSON(w, r, status, p)
}
func secureAllJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	raw, e := orderedjson.Marshal(v)
	if e != nil {
		status = 500
		raw = []byte(`{"code":"internal","message":"internal: response serialization failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
