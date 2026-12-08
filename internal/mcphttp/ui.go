package mcphttp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"otto/internal/access"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/mcp/caller"
	"otto/internal/mcp/uibridge"
	"otto/internal/mcp/uicommands"
	"otto/internal/orderedjson"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"strings"
)

const UIConnHeader = "x-otto-ui-conn"
const MaxUIResultBytes = 1024 * 1024

type UIControlSessions interface {
	Get(context.Context, string) (sessionmodel.Session, error)
	UpdateMeta(context.Context, string, json.RawMessage) (sessionmodel.Session, error)
}
type UIOptions struct {
	Store *state.Store
	// Grants borrows the host-configured cache/invalidator; the handler never
	// closes or replaces the parent-owned authority. Nil builds an uncached repo.
	Grants   *access.GrantsRepo
	Logger   *slog.Logger
	Bridge   *uibridge.Bridge
	Sessions UIControlSessions
	Resolve  func(*http.Request) (auth.Context, error)
	Guard    RequestGuard
}
type UIHandler struct {
	options UIOptions
	roles   *access.RoleChecker
	grants  *access.GrantsRepo
	audit   *audit.AuditRepo
}

func NewUI(options UIOptions) (*UIHandler, error) {
	if options.Store == nil || options.Bridge == nil || options.Sessions == nil || options.Resolve == nil || options.Guard == nil {
		return nil, errors.New("UI HTTP requires actual state, registry, session manager, authentication and independent request guard")
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	grants := options.Grants
	if grants == nil {
		grants = access.NewGrantsRepo(options.Store)
	}
	return &UIHandler{options: options, roles: access.NewRoleChecker(options.Store), grants: grants, audit: audit.New(options.Store)}, nil
}

var uiPatterns = []string{"/api/v1/ui/commands/catalog", "/api/v1/ui/commands/{id}/result", "/api/v1/ui/commands/{id}/progress", "/api/v1/sessions/{id}/ui-control"}

func (h *UIHandler) Handles(r *http.Request) bool {
	for _, pattern := range uiPatterns {
		if _, ok := match(pattern, r.URL.EscapedPath()); ok {
			return true
		}
	}
	return false
}
func (h *UIHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = referenceHeadWriter{w}
	}
	var pattern string
	var params map[string]string
	for _, p := range uiPatterns {
		if v, ok := match(p, r.URL.EscapedPath()); ok {
			pattern = p
			params = v
			break
		}
	}
	if pattern == "" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	telemetryrequest.SelectedRoute(r, pattern)
	catalog := pattern == uiPatterns[0]
	method := "POST"
	if catalog {
		method = "GET"
	}

	a, e := h.options.Resolve(r)
	if e == nil && a.EffectiveUser.ID == "" {
		e = core.Error{Kind: core.Unauthorized}
	}
	if e == nil {
		human := caller.IsHuman(a)
		*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !catalog}))
		e = h.options.Guard(r, a, pattern)
	}
	// The protected source router authenticates and guards its method fallback
	// before returning 405, while unmatched paths remain an ordinary 404.
	if e != nil {
		problem(w, r, e)
		return
	}
	if r.Method != method && !(catalog && r.Method == "HEAD") {
		allow := method
		if catalog {
			allow = "GET,HEAD"
		}
		w.Header().Set("Allow", allow)
		w.WriteHeader(405)
		return
	}
	grant := pattern == uiPatterns[3]
	if e == nil && grant {
		e = h.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, access.Edit, "requires agents:edit")
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	if catalog {
		value, e := orderedjson.Decode([]byte(uicommands.CatalogJSON()))
		if e != nil {
			problem(w, r, core.Error{Kind: core.Internal, Detail: "ui-commands.json: " + e.Error()})
			return
		}
		writeJSON(w, r, 200, value)
		return
	}
	schema := uiProgressSchema
	limit := httpjson.DefaultBodyLimit
	what := "reporting UI command progress"
	if pattern == uiPatterns[1] {
		schema = uiReplySchema
		limit = MaxUIResultBytes
		what = "reporting a UI command result"
	} else if grant {
		schema = uiControlSchema
		what = "changing UI control"
	}
	fields, ok := decodeUIBody(w, r, schema, limit)
	if !ok {
		return
	}
	if !caller.IsHuman(a) {
		problem(w, r, forbidden(what+" needs a person's own Otto sign-in; an agent session's or MCP credential cannot do it"))
		return
	}
	id := params["id"]
	if grant {
		enabled := *httpjson.BoolField(fields, "enabled")
		session, e := h.options.Sessions.Get(r.Context(), id)
		if e != nil {
			problem(w, r, e)
			return
		}
		user := a.EffectiveUser
		if enabled {
			if session.CreatedBy != user.ID {
				problem(w, r, forbidden("only the session's owner can allow UI control — it drives their Otto window"))
				return
			}
			if a.RealUser.ID != user.ID {
				problem(w, r, forbidden("an impersonated sign-in cannot allow UI control"))
				return
			}
		} else if !access.SessionOwnerOrAdmin(r.Context(), h.roles, user, session.WorkspaceID, session.CreatedBy) {
			problem(w, r, forbidden("only the session's owner or a workspace admin can stop UI control"))
			return
		}
		patch, e := orderedjson.Marshal(uibridge.GrantRecord(enabled, user.ID, chronotime.Now()))
		if e != nil {
			problem(w, r, e)
			return
		}
		updated, e := h.options.Sessions.UpdateMeta(r.Context(), id, patch)
		if e != nil {
			problem(w, r, e)
			return
		}
		if !enabled {
			h.options.Bridge.CancelSession(id, "revoked", uibridge.UIError{Code: "cancelled_by_user", Message: "the user stopped UI control for this session"})
		}
		h.options.Bridge.GrantChanged()
		detail := orderedjson.New()
		detail.Set("session_owner", session.CreatedBy)
		detail.Set("workspace_id", session.WorkspaceID)
		raw, _ := orderedjson.Marshal(detail)
		entry := json.RawMessage(raw)
		action := "ui_control.revoke"
		if enabled {
			action = "ui_control.grant"
		}
		if _, err := h.audit.Insert(r.Context(), audit.NewAuditEntry{UserID: &a.RealUser.ID, Action: action, Target: &id, Detail: &entry}); err != nil {
			h.options.Logger.WarnContext(r.Context(), "audit insert failed (best-effort): "+err.Error(), "action", action)
		}
		writeJSON(w, r, 200, updated)
		return
	}
	conn := uiConnectionHeader(r.Header)
	if pattern == uiPatterns[1] {
		reply := uibridge.Reply{OK: *httpjson.BoolField(fields, "ok")}
		if raw, has := fields["result"]; has {
			reply.Result, e = orderedjson.Decode(raw)
			if e != nil {
				problem(w, r, e)
				return
			}
		}
		if raw, has := fields["error"]; has && string(raw) != "null" {
			errorFields, accepted := httpjson.Parse(raw, uiReplyErrorSchema)
			if accepted != nil {
				problem(w, r, accepted)
				return
			}
			var reported uibridge.ReplyError
			if v := httpjson.StringField(errorFields, "code"); v != nil {
				reported.Code = *v
			}
			if v := httpjson.StringField(errorFields, "message"); v != nil {
				reported.Message = *v
			}
			reply.Error = &reported
		}
		e = h.options.Bridge.Complete(id, a.EffectiveUser.ID, conn, reply)
	} else {
		note := ""
		if v := httpjson.StringField(fields, "note"); v != nil {
			note = *v
		}
		human := false
		if v := httpjson.BoolField(fields, "awaiting_human"); v != nil {
			human = *v
		}
		e = h.options.Bridge.Progress(id, a.EffectiveUser.ID, conn, note, human)
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var uiReplyErrorSchema = httpjson.Schema{Name: "UiReplyError", Fields: []httpjson.Field{{Name: "code", Kind: httpjson.String, Default: true}, {Name: "message", Kind: httpjson.String, Default: true}}}
var uiReplySchema = httpjson.Schema{Name: "UiReply", Fields: []httpjson.Field{{Name: "ok", Kind: httpjson.Bool, Required: true}, {Name: "result", Kind: httpjson.Value, Nullable: true, Default: true}, {Name: "error", Kind: httpjson.Struct, Nullable: true, Default: true, Schema: &uiReplyErrorSchema}}}
var uiProgressSchema = httpjson.Schema{Name: "ProgressReq", Fields: []httpjson.Field{{Name: "note", Kind: httpjson.String, Default: true}, {Name: "awaiting_human", Kind: httpjson.Bool, Default: true}}}
var uiControlSchema = httpjson.Schema{Name: "UiControlReq", DenyUnknown: true, Fields: []httpjson.Field{{Name: "enabled", Kind: httpjson.Bool, Required: true}}}

func decodeUIBody(w http.ResponseWriter, r *http.Request, schema httpjson.Schema, limit int) (map[string]json.RawMessage, bool) {
	media, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if e != nil || !(media == "application/json" || strings.HasPrefix(media, "application/") && strings.HasSuffix(media, "+json")) {
		httpjson.Text(w, 415, "Expected request with `Content-Type: application/json`")
		return nil, false
	}
	raw, e := io.ReadAll(io.LimitReader(r.Body, int64(limit)+1))
	if e != nil {
		httpjson.Text(w, 400, "Failed to buffer the request body: "+e.Error())
		return nil, false
	}
	if len(raw) > limit {
		httpjson.Text(w, 413, "Failed to buffer the request body: length limit exceeded")
		return nil, false
	}
	fields, rejection := httpjson.Parse(raw, schema)
	if rejection != nil {
		httpjson.Text(w, rejection.Status, rejection.Message)
		return nil, false
	}
	return fields, true
}
func uiConnectionHeader(header http.Header) *string {
	raw := header.Get(UIConnHeader)
	for _, b := range []byte(raw) {
		if !(b >= 32 && b < 127 || b == '\t') {
			return nil
		}
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	return &raw
}
