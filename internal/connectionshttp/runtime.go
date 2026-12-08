package connectionshttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/serdejson"
)

func (h *handler) fetchSecret(c connectionsrepo.Connection) (*string, error) {
	if c.SecretRef == nil {
		return nil, nil
	}
	v, ok, e := h.o.Secrets.Get(*c.SecretRef)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, nil
	}
	return &v, nil
}
func (h *handler) open(w http.ResponseWriter, r *http.Request, a auth.Context, c connectionsrepo.Connection, m map[string]json.RawMessage) {
	if e := h.ownerCheck(r, a, c); e != nil {
		problem(w, r, e)
		return
	}
	if e := h.o.Policy.Authorize(r.Context(), a, c, "shell"); e != nil {
		problem(w, r, e)
		return
	}
	ws := c.WorkspaceID
	if ws == nil {
		ws = stringField(m, "workspace_id")
	}
	if ws == nil {
		problem(w, r, invalid("opening a global connection requires 'workspace_id'"))
		return
	}
	enforced, e := h.o.Policy.Enforced(r.Context(), c.ID)
	if e != nil {
		problem(w, r, e)
		return
	}
	role := auth.Editor
	if enforced {
		role = auth.Viewer
	}
	if e = h.o.Policy.Workspace(r.Context(), a, *ws, role); e != nil {
		problem(w, r, e)
		return
	}
	if e = h.o.Policy.Authorize(r.Context(), a, c, "shell"); e != nil {
		problem(w, r, e)
		return
	}
	a, e = h.refreshActor(r.Context(), a)
	if e != nil {
		problem(w, r, e)
		return
	}
	if a.EffectiveUser.Disabled {
		problem(w, r, forbidden("account disabled"))
		return
	}
	if !root(a, r.Context()) && enforced && c.Kind != connectionsrepo.SSH {
		problem(w, r, forbidden("governed database/custom profiles cannot open unrestricted terminal sessions"))
		return
	}
	if h.o.Open == nil {
		problem(w, r, internal("connection session runtime is not configured"))
		return
	}
	secret, e := h.fetchSecret(c)
	if e != nil {
		problem(w, r, e)
		return
	}
	session, e := h.o.Open(r.Context(), a, c, *ws, stringField(m, "title"), secret)
	if e == nil {
		h.o.Repo.StampOpened(r.Context(), c.ID)
	}
	respond(w, r, session, e)
}
func (h *handler) test(w http.ResponseWriter, r *http.Request, a auth.Context, c connectionsrepo.Connection) {
	if e := h.checkRole(r, a, c, false); e != nil {
		problem(w, r, e)
		return
	}
	if e := h.ownerCheck(r, a, c); e != nil {
		problem(w, r, e)
		return
	}
	if e := h.o.Policy.Authorize(r.Context(), a, c, "configure"); e != nil {
		problem(w, r, e)
		return
	}
	switch c.Kind {
	case connectionsrepo.Mysql, connectionsrepo.Postgres, connectionsrepo.Redis, connectionsrepo.Mongodb, connectionsrepo.Clickhouse:
		if h.o.NativeDBTest != nil {
			response, e := h.o.NativeDBTest(r.Context(), a, c)
			if e == nil && h.o.KeyPermissionsWarning != nil {
				response.WarnKeyPerms = h.o.KeyPermissionsWarning(c.Params)
			}
			respond(w, r, response, e)
			return
		}
	}
	if h.o.Test == nil {
		problem(w, r, internal("connection probe runtime is not configured"))
		return
	}
	secret, e := h.fetchSecret(c)
	if e != nil {
		problem(w, r, e)
		return
	}
	response, e := h.o.Test(r.Context(), a, c, secret)
	if e == nil && h.o.KeyPermissionsWarning != nil {
		response.WarnKeyPerms = h.o.KeyPermissionsWarning(c.Params)
	}
	respond(w, r, response, e)
}
func (h *handler) unsaved(w http.ResponseWriter, r *http.Request, a auth.Context) {
	m, ok := decodeUnsaved(w, r)
	if !ok {
		return
	}
	ws := *stringField(m, "workspace_id")
	if e := h.o.Policy.Workspace(r.Context(), a, ws, auth.Editor); e != nil {
		problem(w, r, e)
		return
	}
	current, actorErr := h.refreshActor(r.Context(), a)
	if actorErr != nil {
		problem(w, r, actorErr)
		return
	}
	a = current
	if !root(a, r.Context()) || a.EffectiveUser.Disabled {
		problem(w, r, forbidden("only root can test connection settings before they are saved"))
		return
	}
	kindName, enumErr := serdejson.ParseEnum(m["kind"], kinds)
	if enumErr != nil {
		problem(w, r, enumErr)
		return
	}
	kind, _ := connectionsrepo.ParseConnectionKind(kindName)
	if kind != connectionsrepo.SSH {
		problem(w, r, invalid("only SSH settings are tested here — database kinds use /connections/unsaved/db/test"))
		return
	}
	params := m["params"]
	if params == nil {
		params = json.RawMessage(`null`)
	}
	normalized, valueErr := materializeValue(params)
	if valueErr != nil {
		problem(w, r, valueErr)
		return
	}
	params = normalized
	if e := h.o.Validate(kind, params, false); e != nil {
		problem(w, r, e)
		return
	}
	if h.o.TestUnsaved == nil {
		problem(w, r, internal("unsaved connection probe runtime is not configured"))
		return
	}
	response, e := h.o.TestUnsaved(r.Context(), a, kind, params)
	if e == nil && h.o.KeyPermissionsWarning != nil {
		response.WarnKeyPerms = h.o.KeyPermissionsWarning(params)
	}
	respond(w, r, response, e)
}
