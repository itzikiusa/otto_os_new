package mcphttp

import (
	"errors"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mcp/agentrefs"
	"otto/internal/mcp/caller"
	"otto/internal/orderedjson"
	"otto/internal/telemetryrequest"
)

// ReferencesOptions keeps source discovery separate from control-plane MCP
// grants. Each read is reauthorized by the real native list endpoint instead.
type ReferencesOptions struct {
	Service *agentrefs.Service
	Resolve func(*http.Request) (auth.Context, error)
	Guard   RequestGuard
}
type ReferencesHandler struct{ options ReferencesOptions }

func NewReferences(options ReferencesOptions) (http.Handler, error) {
	if options.Service == nil || options.Resolve == nil || options.Guard == nil {
		return nil, errors.New("reference HTTP requires actual references, authentication resolver and independent request guard")
	}
	return &ReferencesHandler{options: options}, nil
}

type referenceHeadWriter struct{ http.ResponseWriter }

func (w referenceHeadWriter) Write(raw []byte) (int, error) { return len(raw), nil }
func (h *ReferencesHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead {
		w = referenceHeadWriter{w}
	}
	path := r.URL.EscapedPath()
	if path != "/api/v1/refs/directory" && path != "/api/v1/refs/resolve" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + path})
		return
	}
	telemetryrequest.SelectedRoute(r, path)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET,HEAD")
		w.WriteHeader(405)
		return
	}
	credential, err := h.options.Resolve(r)
	if err == nil && credential.EffectiveUser.ID == "" {
		err = core.Error{Kind: core.Unauthorized}
	}
	if err == nil {
		*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !caller.IsHuman(credential)}))
		err = h.options.Guard(r, credential, path)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	request := &call{w: w, r: r, a: credential}
	known := []string{"kind", "workspace_id", "prefer_workspace_id"}
	if path == "/api/v1/refs/resolve" {
		known = append(known, "ref", "arg")
	}
	values, err := query(request, known...)
	if err != nil {
		return
	}
	key, found := values["kind"]
	if !found {
		_ = queryFailure(request, "missing field `kind`")
		return
	}
	if err := agentrefs.RejectRestricted(credential); err != nil {
		problem(w, r, err)
		return
	}
	kind, ok := agentrefs.KindOf(key)
	if !ok {
		problem(w, r, agentrefs.UnknownKindError(key))
		return
	}
	nonempty := func(value *string) *string {
		if value == nil || *value == "" {
			return nil
		}
		return value
	}
	current := nonempty(values.optional("prefer_workspace_id"))
	if current == nil {
		current = h.options.Service.CallerSessionWorkspace(r.Context(), credential)
	}
	filter := nonempty(values.optional("workspace_id"))
	var result any
	if path == "/api/v1/refs/directory" {
		result, err = h.options.Service.Directory(r.Context(), credential, kind, filter, current)
	} else {
		argument := kind.Key + "_id"
		if override := values.optional("arg"); override != nil {
			argument = *override
		}
		var candidate agentrefs.Candidate
		var by agentrefs.MatchedBy
		candidate, by, err = h.options.Service.Resolve(r.Context(), credential, kind, argument, values.optional("ref"), filter, current)
		if err == nil {
			value := orderedjson.New()
			value.Set("kind", kind.Key)
			value.Set("id", candidate.ID)
			value.Set("label", candidate.Label)
			value.Set("workspace_id", referenceOption(candidate.WorkspaceID))
			value.Set("workspace_name", referenceOption(candidate.WorkspaceName))
			value.Set("matched_by", by.Describe(kind))
			value.Set("item", candidate.JSON(kind, current))
			result = value
		}
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, result)
}
func referenceOption(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}
