package httpapi

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/telemetryrequest"
	"strings"

	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/plugins/protocol"
	"otto/internal/sourceform"
)

type tokenRegistry interface {
	FindEnabledByToken(ctx context.Context, token string) (*protocol.Record, error)
}

func (h *Handler) host(w http.ResponseWriter, r *http.Request, path string) {
	allowed := ""
	switch path {
	case "/repos", "/jira/accounts", "/jira/credentials":
		allowed = "GET,HEAD"
	case "/agents/run":
		allowed = "POST"
	default:
		http.NotFound(w, r)
		return
	}
	telemetryrequest.SelectedRoute(r, "/api/v1/plugin-host"+path)
	if !methodAllowed(r.Method, allowed) {
		methodNotAllowed(w, allowed)
		return
	}
	// Axum Query/Json extractors finish before entering auth_plugin.
	var account string
	var req protocol.AgentRunRequest
	switch path {
	case "/jira/credentials":
		seen := false
		for _, pair := range sourceform.Pairs(r.URL.RawQuery) {
			if pair.Key != "account" {
				continue
			}
			if seen {
				text(w, r, 400, "Failed to deserialize query string: duplicate field `account`")
				return
			}
			seen = true
			account = pair.Value
		}
		if !seen {
			text(w, r, 400, "Failed to deserialize query string: missing field `account`")
			return
		}
	case "/agents/run":
		fields, ok := httpjson.Decode(w, r, protocol.AgentRunSchema())
		if !ok {
			return
		}
		req.Prompt = *httpjson.StringField(fields, "prompt")
		req.Cwd = httpjson.StringField(fields, "cwd")
		req.Model = httpjson.StringField(fields, "model")
		req.Provider = httpjson.StringField(fields, "provider")
	}
	header := r.Header.Get("Authorization")
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || token == "" {
		text(w, r, 401, "missing plugin token")
		return
	}
	registry, ok := h.o.Manager.Registry().(tokenRegistry)
	if !ok {
		text(w, r, 500, "plugin registry does not implement enabled-token lookup")
		return
	}
	record, err := registry.FindEnabledByToken(r.Context(), token)
	if err != nil {
		text(w, r, 500, err.Error())
		return
	}
	if record == nil {
		text(w, r, 401, "invalid plugin token")
		return
	}
	switch path {
	case "/repos":
		value, err := h.o.Host.Repos(r.Context())
		if err != nil {
			text(w, r, 500, err.Error())
			return
		}
		if value == nil {
			value = []protocol.HostRepo{}
		}
		jsonResponse(w, r, 200, value)
	case "/jira/accounts":
		value, err := h.o.Host.JiraAccounts(r.Context())
		if err != nil {
			text(w, r, 500, err.Error())
			return
		}
		if value == nil {
			value = []protocol.HostJiraAccount{}
		}
		jsonResponse(w, r, 200, value)
	case "/jira/credentials":
		value, err := h.o.Host.JiraCredentials(r.Context(), account)
		if err != nil {
			hostError(w, r, err)
			return
		}
		jsonResponse(w, r, 200, value)
	case "/agents/run":
		value, err := h.o.Host.RunAgent(r.Context(), req)
		if err != nil {
			var domain core.Error
			if errors.As(err, &domain) && domain.Kind == core.Invalid {
				text(w, r, 400, domain.Detail)
			} else {
				text(w, r, 500, err.Error())
			}
			return
		}
		jsonResponse(w, r, 200, protocol.AgentRunResponse{Text: value})
	}
}
func hostError(w http.ResponseWriter, r *http.Request, err error) {
	var domain core.Error
	if errors.As(err, &domain) {
		text(w, r, domain.Status(), err.Error())
		return
	}
	text(w, r, 500, err.Error())
}
