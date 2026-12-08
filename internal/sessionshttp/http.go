package sessionshttp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
)

type route struct {
	pattern, allow, id, ws, action, request string
	allowed                                 bool
}

func lookup(r *http.Request) route {
	p := r.URL.EscapedPath()
	read := r.Method == "GET" || r.Method == "HEAD"
	switch p {
	case "/api/v1/sessions":
		return route{pattern: p, allow: "GET,HEAD", allowed: read, action: "list-all"}
	case "/api/v1/sessions/bulk":
		return route{pattern: p, allow: "POST", allowed: r.Method == "POST", action: "bulk"}
	case "/api/v1/app/kill-sessions":
		return route{pattern: p, allow: "POST", allowed: r.Method == "POST", action: "kill-all"}
	}
	if tail, ok := strings.CutPrefix(p, "/api/v1/workspaces/"); ok {
		parts := strings.Split(tail, "/")
		if len(parts) == 3 && parts[0] != "" && parts[1] == "sessions" && parts[2] == "open" {
			return route{pattern: "/api/v1/workspaces/{id}/sessions/open", allow: "POST", allowed: r.Method == "POST", ws: parts[0], action: "open"}
		}
		if len(parts) == 2 && parts[0] != "" && (parts[1] == "relay" || parts[1] == "broadcast") {
			return route{pattern: "/api/v1/workspaces/{id}/" + parts[1], allow: "POST", allowed: r.Method == "POST", ws: parts[0], action: parts[1]}
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "sessions" {
			return route{pattern: "/api/v1/workspaces/{id}/sessions", allow: "GET,HEAD,POST", allowed: read || r.Method == "POST", ws: parts[0], action: "workspace"}
		}
		return route{}
	}
	tail, ok := strings.CutPrefix(p, "/api/v1/sessions/")
	if !ok {
		return route{}
	}
	parts := strings.Split(tail, "/")
	if parts[0] == "" {
		return route{}
	}
	if len(parts) == 1 {
		return route{pattern: "/api/v1/sessions/{id}", allow: "GET,HEAD,PATCH,DELETE", allowed: read || r.Method == "PATCH" || r.Method == "DELETE", id: parts[0]}
	}
	if len(parts) == 3 && parts[1] == "files" && (parts[2] == "browse" || parts[2] == "read") {
		return route{pattern: "/api/v1/sessions/{id}/files/" + parts[2], allow: "GET,HEAD", allowed: read, id: parts[0], action: "files-" + parts[2]}
	}
	if len(parts) == 2 && parts[1] == "control" {
		return route{pattern: "/api/v1/sessions/{id}/control", allow: "GET,HEAD", allowed: read, id: parts[0], action: "native-control"}
	}
	if len(parts) == 3 && parts[1] == "control" && parts[2] == "requests" {
		return route{pattern: "/api/v1/sessions/{id}/control/requests", allow: "GET,HEAD", allowed: read, id: parts[0], action: "native-requests"}
	}
	if len(parts) == 5 && parts[1] == "control" && parts[2] == "requests" && parts[4] == "answer" {
		return route{pattern: "/api/v1/sessions/{id}/control/requests/{request_id}/answer", allow: "POST", allowed: r.Method == "POST", id: parts[0], action: "native-answer", request: parts[3]}
	}
	if len(parts) == 3 && parts[1] == "control" {
		switch parts[2] {
		case "attach", "turn", "interrupt", "resume":
			return route{pattern: "/api/v1/sessions/{id}/control/" + parts[2], allow: "POST", allowed: r.Method == "POST", id: parts[0], action: "native-" + parts[2]}
		}
		return route{}
	}
	if len(parts) != 2 {
		return route{}
	}
	rt := route{pattern: "/api/v1/sessions/{id}/" + parts[1], allow: "POST", allowed: r.Method == "POST", id: parts[0], action: parts[1]}
	switch rt.action {
	case "restart", "resume", "archive", "unarchive", "kill", "input", "message":
	case "screen", "wait", "slash-commands", "network":
		rt.allow = "GET,HEAD"
		rt.allowed = read
	default:
		return route{}
	}
	return rt
}

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(b []byte) (int, error) {
	if w.Header().Get("Content-Length") == "" {
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	}
	return len(b), nil
}
func pathID(w http.ResponseWriter, raw string) (string, bool) {
	v, e := url.PathUnescape(raw)
	if e != nil || !utf8.ValidString(v) {
		httpjson.Text(w, 400, "Invalid URL: Cannot percent-decode invalid UTF-8")
		return "", false
	}
	return v, true
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	write(w, r, status, p)
}
func write(w http.ResponseWriter, r *http.Request, status int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(v); e != nil {
		status = 500
		_, p := core.AsProblem(e)
		buf.Reset()
		_ = enc.Encode(p)
	}
	b := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(b)
	}
}
func respond(w http.ResponseWriter, r *http.Request, v any, e error) {
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, v)
}
func (h *handler) admit(w http.ResponseWriter, r *http.Request, rt route) (auth.Context, bool) {
	a, e := h.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return a, false
	}
	if a.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return a, false
	}
	// Publish source request authority before the scope branch can return.
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human(a), RootWithheld: !human(a) && !read}))
	if a.MCPOnly {
		problem(w, r, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
		return a, false
	}
	if (rt.action == "files-browse" || rt.action == "files-read") && ownAgent(a) != nil {
		problem(w, r, forbidden("an agent session credential cannot read host files"))
		return a, false
	}
	if a.Scope != nil {
		s := a.Scope
		detail := "share token is scoped to a single session"
		if s.OTPPending {
			detail = "share requires email-OTP verification"
		} else if (r.Method == "GET" && rt.pattern == "/api/v1/sessions/{id}" || r.Method == "POST" && rt.action == "input" && s.Role == auth.Editor) && rt.id == s.SessionID || nativeControlAction(rt.action) && nativeShareAllowed(a, rt, r.Method) {
			// Source returns directly from the scope branch: no feature/host gate.
			return a, true
		}
		problem(w, r, forbidden(detail))
		return a, false
	}
	if e = h.o.Policy.Authorize(r, a, rt.pattern); e != nil {
		problem(w, r, e)
		return a, false
	}
	return a, true
}
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	rt := lookup(r)
	if rt.pattern == "" {
		w.WriteHeader(404)
		return
	}
	if !rt.allowed {
		w.Header().Set("Allow", rt.allow)
		w.WriteHeader(405)
		return
	}
	if (rt.action == "files-browse" || rt.action == "files-read" || rt.action == "slash-commands" || rt.action == "network") && h.o.Shutdown.Err() != nil {
		problem(w, r, core.Error{Kind: core.Conflict, Detail: "session auxiliary reads are closed"})
		return
	}
	a, ok := h.admit(w, r, rt)
	if !ok {
		return
	}
	if rt.ws != "" {
		rt.ws, ok = pathID(w, rt.ws)
		if !ok {
			return
		}
	}
	if rt.id != "" {
		rt.id, ok = pathID(w, rt.id)
		if !ok {
			return
		}
	}
	if nativeControlAction(rt.action) {
		h.nativeControl(w, r, a, rt)
		return
	}
	if rt.action == "files-browse" || rt.action == "files-read" || rt.action == "slash-commands" || rt.action == "network" {
		h.auxRead(w, r, a, rt)
		return
	}
	if rt.action == "open" {
		h.open(w, r, a, rt.ws)
		return
	}
	if rt.action == "relay" || rt.action == "broadcast" {
		h.fanout(w, r, a, rt.ws, rt.action)
		return
	}
	if rt.action == "message" {
		h.message(w, r, a, rt.id)
		return
	}
	if rt.action == "workspace" || rt.action == "list-all" {
		if r.Method == "POST" {
			h.create(w, r, a, rt.ws)
		} else {
			h.list(w, r, a, rt.ws)
		}
		return
	}
	if rt.action == "bulk" {
		h.bulk(w, r, a)
		return
	}
	if rt.action == "kill-all" {
		if !a.EffectiveUser.IsRoot {
			problem(w, r, forbidden("only root may kill all sessions"))
			return
		}
		n, e := h.o.Manager.ShutdownAll(r.Context())
		respond(w, r, map[string]int{"killed": n}, e)
		return
	}
	if r.Method == "PATCH" {
		h.patch(w, r, a, rt.id)
		return
	}
	if rt.action == "wait" {
		h.wait(w, r, a, rt.id)
		return
	}
	if rt.action == "input" {
		h.input(w, r, a, rt.id)
		return
	}
	if rt.action == "" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		row, err := h.detail.read(r.Context(), a, rt.id)
		respond(w, r, row, err)
		return
	}
	s, e := h.o.Manager.Get(r.Context(), rt.id)
	if e != nil {
		problem(w, r, e)
		return
	}
	if rt.action == "screen" {
		if e = h.o.Policy.Workspace(r.Context(), a, s.WorkspaceID, auth.Viewer); e != nil {
			problem(w, r, e)
			return
		}
	}
	if e = h.o.Policy.Session(r.Context(), a, s); e != nil {
		problem(w, r, e)
		return
	}
	if rt.action == "screen" {
		h.screen(w, r, s.ID)
		return
	}
	if e = AgentInputRule(ownAgent(a), s, true); e != nil {
		problem(w, r, e)
		return
	}
	switch rt.action {
	case "restart":
		v, e := h.o.Manager.Restart(r.Context(), s.ID, nil)
		respond(w, r, v, e)
	case "resume":
		if s.Archived {
			problem(w, r, core.Error{Kind: core.Conflict, Detail: "session is archived — unarchive it first"})
			return
		}
		if e = h.o.Manager.EnsureLive(r.Context(), s.ID); e != nil {
			problem(w, r, e)
			return
		}
		if !h.o.Manager.IsLive(s.ID) {
			problem(w, r, core.Error{Kind: core.Conflict, Detail: "session cannot be resumed — no supported resumable process is available"})
			return
		}
		v, e := h.o.Manager.Get(r.Context(), s.ID)
		respond(w, r, v, e)
	case "archive":
		v, e := h.o.Manager.Archive(r.Context(), s.ID)
		respond(w, r, v, e)
	case "unarchive":
		v, e := h.o.Manager.Unarchive(r.Context(), s.ID)
		respond(w, r, v, e)
	case "kill":
		if e = h.o.Manager.KillSession(r.Context(), s.ID); e != nil {
			problem(w, r, e)
			return
		}
		v, e := h.o.Manager.Get(r.Context(), s.ID)
		respond(w, r, v, e)
	default:
		if e = h.o.Manager.Remove(r.Context(), s.ID); e != nil {
			problem(w, r, e)
			return
		}
		w.WriteHeader(204)
	}
}

type SessionOut struct {
	sessionmodel.Session
	Live    bool   `json:"live"`
	Viewers uint32 `json:"viewers"`
	Held    bool   `json:"held"`
}

func (h *handler) withLive(r *http.Request, rows []sessionmodel.Session) []SessionOut {
	persistence := false
	for _, s := range rows {
		if h.o.Manager.RunsInHolder(s.ID) {
			persistence = h.o.Manager.PersistenceEnabled(r.Context())
			break
		}
	}
	out := make([]SessionOut, 0, len(rows))
	for _, s := range rows {
		out = append(out, SessionOut{s, h.o.Manager.IsLive(s.ID), uint32(h.o.Manager.AttachedCount(s.ID)), persistence && h.o.Manager.RunsInHolder(s.ID)})
	}
	return out
}
func (h *handler) list(w http.ResponseWriter, r *http.Request, a auth.Context, ws string) {
	q, ok := parseListQuery(w, r)
	if !ok {
		return
	}
	scopes := []sessionsrepo.Scope{}
	if ws != "" {
		if e := h.o.Policy.Workspace(r.Context(), a, ws, auth.Viewer); e != nil {
			problem(w, r, e)
			return
		}
		scope := sessionsrepo.Scope{WorkspaceID: ws}
		if !a.EffectiveUser.IsRoot && h.o.Policy.Workspace(r.Context(), a, ws, auth.Admin) != nil {
			scope.Owner = &a.EffectiveUser.ID
		}
		scopes = append(scopes, scope)
	} else {
		if q.ids == nil && q.archived == nil {
			v := false
			q.archived = &v
		}
		if a.EffectiveUser.IsRoot {
			all, e := h.o.Workspaces.ListAll(r.Context())
			if e != nil {
				problem(w, r, e)
				return
			}
			for _, ws := range all {
				scopes = append(scopes, sessionsrepo.Scope{WorkspaceID: ws.ID})
			}
		} else {
			all, e := h.o.Workspaces.ListForUser(r.Context(), a.EffectiveUser.ID)
			if e != nil {
				problem(w, r, e)
				return
			}
			for _, ws := range all {
				if ws.ID == workspaces.ScratchWorkspaceID {
					continue
				}
				scope := sessionsrepo.Scope{WorkspaceID: ws.ID}
				if ws.MyRole != workspaces.Admin {
					scope.Owner = &a.EffectiveUser.ID
				}
				scopes = append(scopes, scope)
			}
			scopes = append(scopes, sessionsrepo.Scope{WorkspaceID: workspaces.ScratchWorkspaceID, Owner: &a.EffectiveUser.ID})
		}
	}
	filter, e := q.filter()
	if e != nil {
		problem(w, r, e)
		return
	}
	rows, e := h.o.Manager.ListFiltered(r.Context(), scopes, filter)
	if e != nil {
		problem(w, r, e)
		return
	}
	rows = h.o.Policy.Visible(r.Context(), a, rows)
	write(w, r, 200, h.withLive(r, rows))
}

var createSchema = httpjson.Schema{Name: "CreateSessionReq", Fields: []httpjson.Field{{Name: "kind", Kind: httpjson.Enum, Required: true, Variants: []string{"agent", "connection"}}, {Name: "provider", Kind: httpjson.String, Nullable: true}, {Name: "title", Kind: httpjson.String, Nullable: true}, {Name: "cwd", Kind: httpjson.String, Nullable: true}, {Name: "connection_id", Kind: httpjson.String, Nullable: true}, {Name: "meta", Kind: httpjson.Value, Nullable: true}, {Name: "model", Kind: httpjson.String, Nullable: true}}}
var updateSchema = httpjson.Schema{Name: "UpdateSessionReq", Fields: []httpjson.Field{{Name: "title", Kind: httpjson.String, Nullable: true}, {Name: "meta", Kind: httpjson.Value, Nullable: true}}}
var inputSchema = httpjson.Schema{Name: "SendInputReq", Fields: []httpjson.Field{{Name: "text", Kind: httpjson.String, Required: true}, {Name: "submit", Kind: httpjson.Bool, Nullable: true}}}

func (h *handler) create(w http.ResponseWriter, r *http.Request, a auth.Context, wsid string) {
	fields, ok := httpjson.Decode(w, r, createSchema)
	if !ok {
		return
	}
	if e := h.o.Policy.Workspace(r.Context(), a, wsid, auth.Editor); e != nil {
		problem(w, r, e)
		return
	}
	kind, _ := serdejson.ParseEnum(fields["kind"], []string{"agent", "connection"})
	req := sessionmanager.CreateRequest{Kind: sessionmodel.Kind(kind), Provider: httpjson.StringField(fields, "provider"), Title: httpjson.StringField(fields, "title"), CWD: httpjson.StringField(fields, "cwd"), ConnectionID: httpjson.StringField(fields, "connection_id"), Model: httpjson.StringField(fields, "model"), Meta: fields["meta"]}
	if len(req.Meta) == 0 || string(req.Meta) == "null" {
		req.Meta = json.RawMessage(`{}`)
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(req.Meta, &m) == nil && m != nil {
		if _, ok := m["work"]; !ok {
			m["work"] = json.RawMessage(`{"origin":"manual"}`)
		}
		if own := ownAgent(a); own != nil {
			m["delegated_by"], _ = json.Marshal(*own)
		} else {
			delete(m, "delegated_by")
		}
		req.Meta, _ = json.Marshal(m)
	}
	ws, e := h.o.Workspaces.Get(r.Context(), wsid)
	if e != nil {
		problem(w, r, e)
		return
	}
	if own := ownAgent(a); own != nil {
		if e = h.o.Manager.CheckAgentCWD(r.Context(), ws, *own, req.CWD); e != nil {
			problem(w, r, e)
			return
		}
	}
	v, e := h.o.Manager.Create(r.Context(), ws, a.EffectiveUser.ID, req, nil)
	respond(w, r, v, e)
}
func (h *handler) input(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	f, ok := httpjson.Decode(w, r, inputSchema)
	if !ok {
		return
	}
	s, e := h.o.Manager.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	if e = h.o.Policy.Workspace(r.Context(), a, s.WorkspaceID, auth.Editor); e != nil {
		problem(w, r, e)
		return
	}
	if e = h.o.Policy.Session(r.Context(), a, s); e != nil {
		problem(w, r, e)
		return
	}
	if e = AgentInputRule(ownAgent(a), s, false); e != nil {
		problem(w, r, e)
		return
	}
	text := *httpjson.StringField(f, "text")
	submit := httpjson.BoolField(f, "submit")
	if submit == nil || *submit {
		if s.Kind == sessionmodel.Agent && (s.Provider == "claude" || s.Provider == "codex") {
			e = h.o.Manager.HumanSubmitText(r.Context(), id, a.EffectiveUser.ID, a.Scope != nil, text)
		} else {
			e = h.o.Manager.HumanInput(r.Context(), id, a.EffectiveUser.ID, a.Scope != nil, true, []byte(text+"\n"))
		}
	} else {
		e = h.o.Manager.HumanInput(r.Context(), id, a.EffectiveUser.ID, a.Scope != nil, true, []byte(text))
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	w.WriteHeader(200)
}
func (h *handler) screen(w http.ResponseWriter, r *http.Request, id string) {
	write(w, r, 200, h.o.Manager.CaptureScreen(id))
}
