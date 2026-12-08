package sessionshttp

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/sessionmanager"
	"otto/internal/state"
)

// NewAdmin is separate from the workspace/session-owner router: source admin
// sessions intentionally bypass ownership through the actual Users:Admin gate.
// The projection and keyset SQL live in the source admin handler as well.
type AdminOptions struct {
	Store   *state.Store
	Manager *sessionmanager.Manager
	Audit   *audit.AuditRepo
	Resolve func(*http.Request) (auth.Context, error)
	Policy  Policy
	Warn    func(string, error)
}
type adminHandler struct{ o AdminOptions }

func NewAdmin(o AdminOptions) (http.Handler, error) {
	if o.Store == nil || o.Manager == nil || o.Audit == nil || o.Resolve == nil || o.Policy == nil {
		return nil, errors.New("sessionshttp admin: actual store, manager, audit, authentication and policy are required")
	}
	return &adminHandler{o}, nil
}
func adminRoute(r *http.Request) route {
	p := r.URL.EscapedPath()
	if p == "/api/v1/admin/sessions" {
		return route{pattern: p, allow: "GET,HEAD", allowed: r.Method == "GET" || r.Method == "HEAD", action: "admin-list"}
	}
	tail, ok := strings.CutPrefix(p, "/api/v1/admin/sessions/")
	if !ok {
		return route{}
	}
	parts := strings.Split(tail, "/")
	if len(parts) != 2 || parts[0] == "" || (parts[1] != "terminate" && parts[1] != "remove") {
		return route{}
	}
	return route{pattern: "/api/v1/admin/sessions/{id}/" + parts[1], id: parts[0], action: parts[1], allow: "POST", allowed: r.Method == "POST"}
}
func (h *adminHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	rt := adminRoute(r)
	if rt.pattern == "" {
		w.WriteHeader(404)
		return
	}
	if !rt.allowed {
		w.Header().Set("Allow", rt.allow)
		w.WriteHeader(405)
		return
	}
	admission := handler{o: Options{Resolve: h.o.Resolve, Policy: h.o.Policy}}
	a, ok := admission.admit(w, r, rt)
	if !ok {
		return
	}
	if rt.action == "admin-list" {
		h.list(w, r)
		return
	}
	id, ok := pathID(w, rt.id)
	if !ok {
		return
	}
	s, e := h.o.Manager.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	action := "session.terminated"
	if rt.action == "terminate" {
		e = h.o.Manager.KillSession(r.Context(), id)
		if e == nil {
			h.o.Manager.Evict(id)
		}
	} else {
		h.o.Manager.Evict(id)
		e = h.o.Manager.Remove(r.Context(), id)
		action = "session.removed"
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	detail, _ := json.Marshal(map[string]string{"owner_id": s.CreatedBy, "workspace_id": s.WorkspaceID})
	raw := json.RawMessage(detail)
	if _, e = h.o.Audit.Insert(r.Context(), audit.NewAuditEntry{UserID: &a.EffectiveUser.ID, Action: action, Target: &id, Detail: &raw}); e != nil {
		if h.o.Warn != nil {
			h.o.Warn(action, e)
		} else {
			slog.Warn("audit insert failed (best-effort)", "action", action, "error", e)
		}
	}
	w.WriteHeader(204)
}

type adminQuery struct {
	archived bool
	limit    uint32
	cursor   *string
}

func parseAdminQuery(w http.ResponseWriter, r *http.Request) (adminQuery, bool) {
	q := adminQuery{limit: 200}
	seen := map[string]bool{}
	for _, entry := range strings.Split(r.URL.RawQuery, "&") {
		if entry == "" {
			continue
		}
		k, v, _ := strings.Cut(entry, "=")
		k, v = formDecode(k), formDecode(v)
		if k != "include_archived" && k != "limit" && k != "cursor" {
			continue
		}
		if seen[k] {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+k+"`")
			return q, false
		}
		seen[k] = true
		switch k {
		case "include_archived":
			if v != "true" && v != "false" {
				queryError(w, k, "provided string was not `true` or `false`")
				return q, false
			}
			q.archived = v == "true"
		case "limit":
			n, e := strconv.ParseUint(strings.TrimPrefix(v, "+"), 10, 32)
			if e != nil || v == "" {
				msg := "invalid digit found in string"
				if v == "" {
					msg = "cannot parse integer from empty string"
				} else if e != nil && strings.Contains(e.Error(), "value out of range") {
					msg = "number too large to fit in target type"
				}
				queryError(w, k, msg)
				return q, false
			}
			q.limit = uint32(n)
		case "cursor":
			q.cursor = &v
		}
	}
	if q.limit < 1 {
		q.limit = 1
	}
	if q.limit > 1000 {
		q.limit = 1000
	}
	return q, true
}
func parseAdminCursor(raw string) (at, id string, e error) {
	b, err := hex.DecodeString(raw)
	if err == nil && utf8.Valid(b) {
		var ok bool
		at, id, ok = strings.Cut(string(b), "|")
		if ok && at != "" && id != "" {
			return at, id, nil
		}
	}
	return "", "", core.Error{Kind: core.Invalid, Detail: "malformed sessions cursor"}
}

type adminRow struct {
	ID            string `json:"id"`
	OwnerID       string `json:"owner_id"`
	OwnerUsername string `json:"owner_username"`
	WorkspaceID   string `json:"workspace_id"`
	Kind          string `json:"kind"`
	Provider      string `json:"provider"`
	Title         string `json:"title"`
	Status        string `json:"status"`
	Live          bool   `json:"live"`
	Viewers       uint32 `json:"viewers"`
}
type overviewRow struct {
	adminRow
	createdAt string
}
type adminResponseBody struct {
	Sessions   []adminRow `json:"sessions"`
	NextCursor *string    `json:"next_cursor,omitempty"`
}

func overviewError(e error) error {
	return core.Error{Kind: core.Internal, Detail: "admin sessions overview: " + e.Error()}
}
func (h *adminHandler) list(w http.ResponseWriter, r *http.Request) {
	q, ok := parseAdminQuery(w, r)
	if !ok {
		return
	}
	var at, id *string
	if q.cursor != nil && *q.cursor != "" {
		a, i, e := parseAdminCursor(*q.cursor)
		if e != nil {
			problem(w, r, e)
			return
		}
		at, id = &a, &i
	}
	rows, e := h.o.Store.Reader.QueryContext(r.Context(), `SELECT id,created_at,workspace_id,created_by,kind,provider,title,status FROM sessions WHERE (? OR archived=0) AND (? IS NULL OR created_at < ? OR (created_at = ? AND id < ?)) ORDER BY created_at DESC,id DESC LIMIT ?`, q.archived, at, at, at, id, int64(q.limit)+1)
	if e != nil {
		problem(w, r, overviewError(e))
		return
	}
	projected := make([]overviewRow, 0, int(q.limit)+1)
	for rows.Next() {
		v := overviewRow{}
		if e = rows.Scan(&v.ID, &v.createdAt, &v.WorkspaceID, &v.OwnerID, &v.Kind, &v.Provider, &v.Title, &v.Status); e != nil {
			break
		}
		projected = append(projected, v)
	}
	if e == nil {
		e = rows.Err()
	}
	_ = rows.Close()
	if e != nil {
		problem(w, r, overviewError(e))
		return
	}
	var next *string
	if len(projected) > int(q.limit) {
		projected = projected[:q.limit]
		last := projected[len(projected)-1]
		c := hex.EncodeToString([]byte(last.createdAt + "|" + last.ID))
		next = &c
	}
	users, e := identity.New(h.o.Store).List(r.Context())
	if e != nil {
		problem(w, r, e)
		return
	}
	names := map[string]string{}
	for _, u := range users {
		names[u.ID] = u.Username
	}
	out := make([]adminRow, 0, len(projected))
	for _, v := range projected {
		v.OwnerUsername = v.OwnerID
		if name, ok := names[v.OwnerID]; ok {
			v.OwnerUsername = name
		}
		v.Live = h.o.Manager.IsLive(v.ID)
		v.Viewers = uint32(h.o.Manager.AttachedCount(v.ID))
		out = append(out, v.adminRow)
	}
	write(w, r, 200, adminResponseBody{out, next})
}
