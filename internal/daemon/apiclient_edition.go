package daemon

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"unicode/utf8"

	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/auth"
	"otto/internal/core"
	framews "otto/internal/websocket"
)

const envAPIClientEdition = "OTTO_API_CLIENT_EDITION"

// apiClientEdition controls host admission for the API Client REST, gRPC,
// OAuth, Postman, SecureAll, OpenAPI, and Stream surfaces. Default builds
// preserve Enabled=true. Disabling via build tag (otto_apiclient_disabled),
// OTTO_API_CLIENT_EDITION=disabled, or explicit apiClientExecutionOptions
// fails closed (501 feature_disabled) AFTER auth and workspace-role checks
// without erasing saved SQLite tables, migrations, or secret blobs.
type apiClientEdition struct {
	Enabled bool
}

func resolveAPIClientEdition(explicit *apiClientEdition) apiClientEdition {
	return resolveAPIClientEditionWithEnv(explicit, os.LookupEnv)
}

func resolveAPIClientEditionWithEnv(explicit *apiClientEdition, lookup func(string) (string, bool)) apiClientEdition {
	if explicit != nil {
		return *explicit
	}
	if !apiClientEditionCompiledDefault {
		return apiClientEdition{Enabled: false}
	}
	if lookup == nil {
		lookup = os.LookupEnv
	}
	if raw, ok := lookup(envAPIClientEdition); ok && strings.EqualFold(strings.TrimSpace(raw), "disabled") {
		return apiClientEdition{Enabled: false}
	}
	return apiClientEdition{Enabled: true}
}

func apiClientWorkspaceResource(escapedPath string) (string, string, bool) {
	tail, ok := strings.CutPrefix(escapedPath, "/api/v1/workspaces/")
	if !ok {
		return "", "", false
	}
	wid, rest, ok := strings.Cut(tail, "/")
	if !ok || wid == "" {
		return "", "", false
	}
	after, ok := strings.CutPrefix(rest, "api-client/")
	if !ok || after == "" {
		return "", "", false
	}
	resource, _, _ := strings.Cut(after, "/")
	return wid, resource, true
}

func apiClientWorkspaceID(escapedPath string) (string, bool) {
	wid, _, ok := apiClientWorkspaceResource(escapedPath)
	return wid, ok
}

func apiClientWorkspaceMinRole(method, resource string) auth.Role {
	if method != http.MethodGet && method != http.MethodHead {
		return auth.Editor
	}
	switch resource {
	case "automation-runs", "responses", "cookies", "oauth2", "grpc", "postman", "secure-all", "execute":
		return auth.Editor
	default:
		return auth.Viewer
	}
}

func parseAPIClientStreamWorkspace(rawQuery string) (string, bool, error) {
	seen := false
	wid := ""
	for _, entry := range strings.Split(rawQuery, "&") {
		if entry == "" {
			continue
		}
		k, v, _ := strings.Cut(entry, "=")
		if apiclient.PercentDecode(k) != "workspace_id" {
			continue
		}
		if seen {
			return "", false, core.Error{Kind: core.Invalid, Detail: "duplicate field `workspace_id`"}
		}
		seen = true
		wid = apiclient.PercentDecode(v)
	}
	return wid, seen, nil
}

func newAPIClientDisabledHandler(tokens *auth.Repo, authPolicy authRoutePolicy, resolve func(*http.Request) (auth.Context, error), policy apiClientHostPolicy) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if publicAPIClientOAuth(request) {
			writeJSON(w, request, http.StatusNotImplemented, core.Problem{
				Code:    "feature_disabled",
				Message: "API Client is disabled in this edition",
			})
			return
		}
		escapedPath := request.URL.EscapedPath()
		if escapedPath == "/ws/api-client/stream" {
			serveAPIClientStreamDisabled(w, request, tokens, authPolicy, resolve, policy)
			return
		}
		actor, err := resolve(request)
		if err != nil {
			status, body := core.AsProblem(err)
			writeJSON(w, request, status, body)
			return
		}
		if actor.Scope != nil {
			message := "share token is scoped to a single session"
			if actor.Scope.OTPPending {
				message = "share requires email-OTP verification"
			}
			status, body := core.AsProblem(forbidden(message))
			writeJSON(w, request, status, body)
			return
		}
		if err := policy.Authorize(request, actor, escapedPath); err != nil {
			status, body := core.AsProblem(err)
			writeJSON(w, request, status, body)
			return
		}
		if rawWID, resource, ok := apiClientWorkspaceResource(escapedPath); ok {
			wid, err := url.PathUnescape(rawWID)
			if err != nil || !utf8.ValidString(wid) {
				http.Error(w, "Invalid URL: Invalid UTF-8 in path", http.StatusBadRequest)
				return
			}
			minRole := apiClientWorkspaceMinRole(request.Method, resource)
			if err := policy.Workspace(request.Context(), actor, wid, minRole); err != nil {
				status, body := core.AsProblem(err)
				writeJSON(w, request, status, body)
				return
			}
		}
		writeJSON(w, request, http.StatusNotImplemented, core.Problem{
			Code:    "feature_disabled",
			Message: "API Client is disabled in this edition",
		})
	})
}

func serveAPIClientStreamDisabled(w http.ResponseWriter, request *http.Request, tokens *auth.Repo, authPolicy authRoutePolicy, resolve func(*http.Request) (auth.Context, error), policy apiClientHostPolicy) {
	var actor auth.Context
	var err error
	if _, ok := request.Context().Value(resolvedFeatureKey{}).(auth.Context); ok || request.Header.Get("Authorization") != "" {
		actor, err = resolve(request)
	} else if token, ok := framews.TokenFromSubprotocol(request.Header); ok && tokens != nil {
		actor, err = tokens.Authenticate(request.Context(), token)
		if err == nil {
			if actor.EffectiveUser.ID == "" {
				err = core.Error{Kind: core.Unauthorized}
			} else if actor.MCPOnly {
				err = forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
			}
		}
	} else {
		err = core.Error{Kind: core.Unauthorized}
	}
	if err != nil {
		status, body := core.AsProblem(err)
		writeJSON(w, request, status, body)
		return
	}
	if actor.Scope != nil {
		message := "share token is scoped to a single session"
		if actor.Scope.OTPPending {
			message = "share requires email-OTP verification"
		}
		status, body := core.AsProblem(forbidden(message))
		writeJSON(w, request, status, body)
		return
	}
	session := actor.ManagedSessionID
	if session == nil {
		session = actor.MCPSessionID
	}
	if session != nil && authPolicy.sessionReadOnly(request.Context(), *session) {
		status, body := core.AsProblem(forbidden("this agent session is read-only: it may read but not change anything"))
		writeJSON(w, request, status, body)
		return
	}
	if err := policy.grants.CheckGlobal(request.Context(), actor.EffectiveUser, access.ApiClient, access.Edit, "requires api_client:edit"); err != nil {
		status, body := core.AsProblem(err)
		writeJSON(w, request, status, body)
		return
	}
	wid, hasWID, err := parseAPIClientStreamWorkspace(request.URL.RawQuery)
	if err != nil {
		status, body := core.AsProblem(err)
		writeJSON(w, request, status, body)
		return
	}
	if hasWID {
		if err := policy.Workspace(request.Context(), actor, wid, auth.Editor); err != nil {
			status, body := core.AsProblem(err)
			writeJSON(w, request, status, body)
			return
		}
	}
	writeJSON(w, request, http.StatusNotImplemented, core.Problem{
		Code:    "feature_disabled",
		Message: "API Client is disabled in this edition",
	})
}
