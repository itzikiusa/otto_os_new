package connectionshttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/secrets"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

var kinds = []string{"ssh", "mysql", "redis", "mongodb", "clickhouse", "postgres", "custom"}
var upsertSchema = httpjson.Schema{Name: "UpsertConnectionReq", Fields: []httpjson.Field{{Name: "name", Kind: httpjson.String, Required: true}, {Name: "kind", Kind: httpjson.Enum, Required: true, Variants: kinds}, {Name: "params", Kind: httpjson.Value, Required: true}, {Name: "secret", Kind: httpjson.String, Nullable: true}, {Name: "first_command", Kind: httpjson.String, Nullable: true}, {Name: "section_id", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "environment", Kind: httpjson.Enum, Nullable: true, Default: true, Variants: []string{"dev", "staging", "prod"}}, {Name: "read_only", Kind: httpjson.Bool, Nullable: true, Default: true}}}
var pinSchema = httpjson.Schema{Name: "PinConnectionReq", Fields: []httpjson.Field{{Name: "pinned", Kind: httpjson.Bool, Required: true}}}
var openSchema = httpjson.Schema{Name: "OpenConnectionReq", Fields: []httpjson.Field{{Name: "title", Kind: httpjson.String, Nullable: true}, {Name: "workspace_id", Kind: httpjson.String, Nullable: true}}}
var unsavedSchema = httpjson.Schema{Name: "TestUnsavedConnectionReq", Fields: []httpjson.Field{{Name: "workspace_id", Kind: httpjson.String, Required: true}, {Name: "kind", Kind: httpjson.Enum, Required: true, Variants: kinds}, {Name: "params", Kind: httpjson.Value, Default: true}}}

func decodeUpsert(w http.ResponseWriter, r *http.Request) (upsert, bool) {
	m, ok := httpjson.Decode(w, r, upsertSchema)
	if !ok {
		return upsert{}, false
	}
	u := upsert{Name: *httpjson.StringField(m, "name"), Params: m["params"], Secret: httpjson.StringField(m, "secret"), FirstCommand: httpjson.StringField(m, "first_command"), SectionID: httpjson.StringField(m, "section_id"), ReadOnly: httpjson.BoolField(m, "read_only")}
	normalized, e := materializeValue(u.Params)
	if e != nil {
		problem(w, r, e)
		return upsert{}, false
	}
	u.Params = normalized
	kindName, enumErr := serdejson.ParseEnum(m["kind"], kinds)
	if enumErr != nil {
		problem(w, r, enumErr)
		return upsert{}, false
	}
	u.Kind, _ = connectionsrepo.ParseConnectionKind(kindName)
	if raw, has := m["environment"]; has && string(raw) != "null" {
		name, e := serdejson.ParseEnum(raw, []string{"dev", "staging", "prod"})
		if e != nil {
			problem(w, r, e)
			return upsert{}, false
		}
		v, _ := connectionsrepo.ParseEnvironment(name)
		u.Environment = &v
	}
	return u, true
}
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path, ok := strings.CutPrefix(r.URL.Path, "/api/v1/")
	if !ok {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	parts := strings.Split(path, "/")
	collection := len(parts) == 3 && parts[0] == "workspaces" && parts[1] != "" && parts[2] == "connections"
	resource := len(parts) >= 2 && len(parts) <= 3 && parts[0] == "connections" && parts[1] != ""
	action := ""
	id := ""
	if resource {
		id = parts[1]
		if len(parts) == 3 {
			action = parts[2]
		}
		if len(parts) == 3 && action != "pin" && action != "open" && action != "test" && action != "duplicate" {
			resource = false
		}
	}
	unsaved := resource && id == "unsaved" && action == "test"
	if !collection && !resource {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	allow := "PATCH,DELETE"
	allowed := r.Method == "PATCH" || r.Method == "DELETE"
	if collection {
		allow = "GET,HEAD,POST"
		allowed = r.Method == "GET" || r.Method == "HEAD" || r.Method == "POST"
	} else if action != "" {
		allow = "POST"
		allowed = r.Method == "POST"
		if action == "pin" {
			allow = "PATCH"
			allowed = r.Method == "PATCH"
		}
	}
	if !allowed {
		w.Header().Set("Allow", allow)
		w.WriteHeader(405)
		return
	}
	a, e := h.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return
	}
	if a.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if a.MCPOnly {
		problem(w, r, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
		return
	}
	if a.Scope != nil {
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		problem(w, r, forbidden(detail))
		return
	}
	cap := "edit"
	if collection && (r.Method == "GET" || r.Method == "HEAD") {
		cap = "view"
	}
	if resource && action == "" || action == "duplicate" {
		cap = "admin"
	}
	if resource && !unsaved {
		enforced, e := h.o.Policy.Enforced(r.Context(), id)
		if e != nil {
			problem(w, r, e)
			return
		}
		if enforced {
			cap = "view"
		}
	}
	if e = h.o.Policy.Feature(r.Context(), a, cap); e != nil {
		problem(w, r, e)
		return
	}
	// Axum resolves the body extractor before entering the route handler.
	var decodedUpsert upsert
	var decodedPin bool
	var decodedOpen map[string]json.RawMessage
	if collection && r.Method == "POST" || resource && action == "" && r.Method == "PATCH" {
		var ok bool
		decodedUpsert, ok = decodeUpsert(w, r)
		if !ok {
			return
		}
	}
	if action == "pin" {
		m, ok := httpjson.Decode(w, r, pinSchema)
		if !ok {
			return
		}
		decodedPin = *httpjson.BoolField(m, "pinned")
	}
	if action == "open" {
		var ok bool
		decodedOpen, ok = httpjsonOptional(w, r)
		if !ok {
			return
		}
	}

	if collection {
		ws := parts[1]
		role := auth.Viewer
		if r.Method == "POST" {
			role = auth.Editor
		}
		if e = h.o.Policy.Workspace(r.Context(), a, ws, role); e != nil {
			problem(w, r, e)
			return
		}
		if r.Method == "POST" {
			u := decodedUpsert
			c, e := h.create(r.Context(), a, nil, u)
			respond(w, r, c, e)
			return
		}
		list, e := h.list(r.Context(), a, ws)
		respond(w, r, list, e)
		return
	}
	if unsaved {
		h.unsaved(w, r, a)
		return
	}
	c, e := h.get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	switch action {
	case "open":
		h.open(w, r, a, c, decodedOpen)
		return
	case "test":
		h.test(w, r, a, c)
		return
	case "pin":

		if e = h.checkRole(r, a, c, false); e != nil {
			problem(w, r, e)
			return
		}
		if e = h.o.Policy.Authorize(r.Context(), a, c, "discover"); e != nil {
			problem(w, r, e)
			return
		}
		pinned := decodedPin
		updated, e := h.o.Repo.SetPinned(r.Context(), id, pinned)
		if e == nil {
			updated, e = h.visible(r.Context(), a, updated)
		}
		respond(w, r, updated, e)
		return
	}
	if e = h.checkRole(r, a, c, true); e != nil {
		problem(w, r, e)
		return
	}
	if action == "duplicate" {
		if e = h.o.Policy.Authorize(r.Context(), a, c, "configure"); e != nil {
			problem(w, r, e)
			return
		}
		env := c.Environment
		ro := c.ReadOnly
		copied, e := h.create(r.Context(), a, c.WorkspaceID, upsert{Name: c.Name + " (copy)", Kind: c.Kind, Params: c.Params, FirstCommand: c.FirstCommand, SectionID: c.SectionID, Environment: &env, ReadOnly: &ro})
		respond(w, r, copied, e)
		return
	}
	if e = h.ownerCheck(r, a, c); e != nil {
		problem(w, r, e)
		return
	}
	if r.Method == "PATCH" {
		u := decodedUpsert
		oldTLSKeyRef := tlsClientKeyRef(c.Params)
		updated, e := h.update(r.Context(), a, id, u)
		if e == nil {
			secretChanged := u.Secret != nil || !sameOptional(c.SecretRef, updated.SecretRef)
			newTLSKeyRef := tlsClientKeyRef(updated.Params)
			tlsKeyChanged := oldTLSKeyRef != newTLSKeyRef
			if h.o.ForgetSecret != nil {
				if secretChanged {
					if c.SecretRef != nil {
						h.o.ForgetSecret(*c.SecretRef)
					}
					if updated.SecretRef != nil {
						h.o.ForgetSecret(*updated.SecretRef)
					}
				}
				if tlsKeyChanged {
					if oldTLSKeyRef != "" {
						h.o.ForgetSecret(oldTLSKeyRef)
					}
					if newTLSKeyRef != "" {
						h.o.ForgetSecret(newTLSKeyRef)
					}
				}
			}
			if h.o.CloseConnection != nil && (secretChanged || tlsKeyChanged || !sameJSON(c.Params, updated.Params) || c.ReadOnly != updated.ReadOnly || c.Environment != updated.Environment) {
				h.o.CloseConnection(r.Context(), id)
			}
		}
		respond(w, r, updated, e)
		return
	}
	if e = h.o.Policy.Authorize(r.Context(), a, c, "configure"); e != nil {
		problem(w, r, e)
		return
	}
	h.credentials.Lock()
	current, e := h.o.Repo.Get(r.Context(), id)
	if e == nil {
		e = h.o.Repo.Delete(r.Context(), id)
		if e == nil {
			if current.SecretRef != nil {
				h.reclaim(*current.SecretRef)
			}
			if keyRef := tlsClientKeyRef(current.Params); keyRef != "" {
				h.reclaim(keyRef)
			}
		}
	}
	h.credentials.Unlock()
	if e != nil {
		problem(w, r, e)
		return
	}
	if h.o.ForgetSecret != nil {
		if c.SecretRef != nil {
			h.o.ForgetSecret(*c.SecretRef)
		}
		if current.SecretRef != nil && (c.SecretRef == nil || *current.SecretRef != *c.SecretRef) {
			h.o.ForgetSecret(*current.SecretRef)
		}
		currentKeyRef := tlsClientKeyRef(current.Params)
		if currentKeyRef != "" {
			h.o.ForgetSecret(currentKeyRef)
		}
		if oldKeyRef := tlsClientKeyRef(c.Params); oldKeyRef != "" && oldKeyRef != currentKeyRef {
			h.o.ForgetSecret(oldKeyRef)
		}
	}
	if h.o.CloseConnection != nil {
		h.o.CloseConnection(r.Context(), id)
	}
	w.WriteHeader(204)
}
func (h *handler) checkRole(r *http.Request, a auth.Context, c connectionsrepo.Connection, manage bool) error {
	enforced, e := h.o.Policy.Enforced(r.Context(), c.ID)
	if e != nil {
		return e
	}
	if e = h.o.Policy.Authorize(r.Context(), a, c, "discover"); e != nil {
		return e
	}
	role := auth.Editor
	cap := "edit"
	if manage {
		cap = "admin"
	}
	if enforced {
		role = auth.Viewer
		cap = "view"
	}
	if c.WorkspaceID != nil {
		return h.o.Policy.Workspace(r.Context(), a, *c.WorkspaceID, role)
	}
	return h.o.Policy.Feature(r.Context(), a, cap)
}
func (h *handler) ownerCheck(r *http.Request, a auth.Context, c connectionsrepo.Connection) error {
	private, _ := h.o.Policy.OwnerPrivate(r.Context())
	if !private {
		return nil
	}
	enforced, e := h.o.Policy.Enforced(r.Context(), c.ID)
	if e != nil {
		return e
	}
	if !enforced && !root(a, r.Context()) && c.CreatedBy != a.EffectiveUser.ID {
		return forbidden("connection belongs to another user")
	}
	return nil
}
func respond(w http.ResponseWriter, r *http.Request, v any, e error) {
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, v)
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	switch {
	case errors.Is(e, secrets.ErrLocked):
		e = core.Error{Kind: core.Upstream, Detail: e.Error()}
	case errors.Is(e, secrets.ErrMissing), errors.Is(e, secrets.ErrConflict):
		e = core.Error{Kind: core.Conflict, Detail: e.Error()}
	case errors.Is(e, secrets.ErrInvalid):
		e = core.Error{Kind: core.Invalid, Detail: e.Error()}
	}
	status, p := core.AsProblem(e)
	write(w, r, status, p)
}
func write(w http.ResponseWriter, r *http.Request, status int, v any) {
	b, e := json.Marshal(v)
	if e != nil {
		status = 500
		b = []byte(`{"code":"internal","message":"internal: response serialization failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == "HEAD" {
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	}
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(b)
	}
}
