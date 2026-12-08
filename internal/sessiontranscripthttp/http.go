package sessiontranscripthttp

import (
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
	"strconv"
	"strings"
	"unicode/utf8"
)

func write(w http.ResponseWriter, r *http.Request, status int, v any) {
	b := []byte(transcript.SourceJSON(v))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		w.Write(b)
	}
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	write(w, r, status, p)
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
	if e = h.o.Policy.Authorize(r, a, rt.pattern); e != nil {
		problem(w, r, e)
		return
	}
	id, e := url.PathUnescape(rt.id)
	if e != nil || !utf8.ValidString(id) {
		httpjson.Text(w, 400, "Invalid URL: Cannot percent-decode invalid UTF-8")
		return
	}
	extra, e := url.PathUnescape(rt.extra)
	if e != nil || !utf8.ValidString(extra) {
		httpjson.Text(w, 400, "Invalid URL: Cannot percent-decode invalid UTF-8")
		return
	}
	switch rt.action {
	case "task":
		if fields, ok := httpjson.Decode(w, r, taskSchema); ok {
			h.createTask(w, r, a, id, *httpjson.StringField(fields, "title"), httpjson.StringField(fields, "description"))
		}
	case "history-import":
		if fields, ok := httpjson.Decode(w, r, importSchema); ok {
			h.historyImport(w, r, a, id, *httpjson.StringField(fields, "provider"), *httpjson.StringField(fields, "transcript_path"))
		}
	case "history-rescan":
		if e := h.o.Policy.Workspace(r.Context(), a, id, auth.Editor); e != nil {
			problem(w, r, e)
		} else {
			h.o.Index.Spawn(&id)
			w.WriteHeader(202)
		}
	case "inbox":
		if fields, ok := httpjson.Decode(w, r, inboxSchema); ok {
			h.inbox(w, r, a, id, *httpjson.StringField(fields, "filename"), *httpjson.StringField(fields, "mime"), *httpjson.StringField(fields, "data_b64"))
		}
	case "touch":
		view, ok := parseTouch(w, r)
		if ok {
			h.touch(w, r, a, id, view)
		}
	case "workspace-touch":
		h.touchWorkspace(w, r, a, id)
	case "image":
		h.image(w, r, a, id, extra)
	case "tool":
		h.tool(w, r, a, id, extra)
	case "artifact":
		h.artifact(w, r, a, id, extra)
	case "history-list", "history-page":
		fields := map[string]bool{"q": true, "provider": true, "status": true, "cwd": true, "limit": true}
		if rt.action == "history-list" {
			fields["before"] = true
		} else {
			fields["cursor"] = true
		}
		q, ok := parseQueryFields(w, r, fields, false)
		if ok {
			h.historyList(w, r, a, id, q, rt.action == "history-list")
		}
	case "history-transcript", "history-artifacts", "history-image":
		fields := map[string]bool{"path": true}
		if rt.action == "history-transcript" {
			fields["before"] = true
			fields["limit"] = true
			fields["sub"] = true
		}
		q, ok := parseQueryFields(w, r, fields, true)
		if ok {
			h.historyRead(w, r, a, id, extra, rt.action, q)
		}
	case "artifacts":
		h.artifacts(w, r, a, id)
	default:
		q, ok := parseQuery(w, r)
		if ok {
			h.get(w, r, a, id, q)
		}
	}

}

type query struct {
	before, sub, path                     *string
	search, provider, status, cwd, cursor *string
	limit                                 uint64
}

func parseQueryFields(w http.ResponseWriter, r *http.Request, fields map[string]bool, requiredPath bool) (query, bool) {
	q := query{limit: 60}
	limitCap := uint64(500)
	if fields["q"] {
		q.limit = 100
		limitCap = 1000
	}
	seen := map[string]bool{}
	for _, entry := range strings.Split(r.URL.RawQuery, "&") {
		if entry == "" {
			continue
		}
		k, v, _ := strings.Cut(entry, "=")
		k = formDecode(k)
		v = formDecode(v)
		if !fields[k] {
			continue
		}
		if seen[k] {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+k+"`")
			return q, false
		}
		seen[k] = true
		switch k {
		case "path":
			q.path = &v
		case "q":
			q.search = &v
		case "provider":
			q.provider = &v
		case "status":
			q.status = &v
		case "cwd":
			q.cwd = &v
		case "cursor":
			q.cursor = &v
		case "before":
			q.before = &v
		case "sub":
			if v != "" {
				q.sub = &v
			}
		case "limit":
			n, e := strconv.ParseUint(strings.TrimPrefix(v, "+"), 10, 64)
			if e != nil || v == "" {
				msg := "invalid digit found in string"
				if v == "" {
					msg = "cannot parse integer from empty string"
				} else if e != nil && strings.Contains(e.Error(), "value out of range") {
					msg = "number too large to fit in target type"
				}
				httpjson.Text(w, 400, "Failed to deserialize query string: limit: "+msg)
				return q, false
			}
			q.limit = n
		}
	}
	if requiredPath && q.path == nil {
		httpjson.Text(w, 400, "Failed to deserialize query string: missing field `path`")
		return q, false
	}
	if q.limit < 1 {
		q.limit = 1
	}
	if q.limit > limitCap {
		q.limit = limitCap
	}
	return q, true
}
func (h *handler) get(w http.ResponseWriter, r *http.Request, a auth.Context, id string, q query) {
	s, e := h.o.Manager.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	if e = h.o.Policy.Workspace(r.Context(), a, s.WorkspaceID, auth.Viewer); e != nil {
		problem(w, r, e)
		return
	}
	if e = h.o.Policy.Session(r.Context(), a, s); e != nil {
		problem(w, r, e)
		return
	}
	if metadata(s)["agent_transport"] == "codex_app_server" {
		if r.URL.Query().Has("before") || r.URL.Query().Has("sub") || r.URL.Query().Has("limit") {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "native transcript currently uses a bounded snapshot; before/sub/limit paging is unsupported"})
			return
		}
		v, e := h.o.Manager.NativeTranscript(r.Context(), id)
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, v)
		return
	}
	var before *uint64
	if q.before != nil && *q.before != "" {
		n, e := strconv.ParseUint(strings.TrimPrefix(*q.before, "+"), 10, 64)
		if e != nil {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "bad `before` cursor"})
			return
		}
		before = &n
	}
	resolved, why := h.resolve(r.Context(), s)
	if why != nil {
		p := transcript.ParseProvider(effectiveProvider(s))
		if p == nil {
			v := transcript.ProviderAgy
			p = &v
		}
		write(w, r, 200, transcript.Unavailable(*p, s.ProviderSessionID, *why))
		return
	}
	if q.sub == nil {
		wait := h.o.Manager.IsLive(id)
		if wait {
			h.o.Live.Touch(s, resolved.provider, resolved.path)
		}
		if page := h.o.Live.Page(r.Context(), id, resolved.provider, resolved.path, before, int(q.limit), wait); page != nil {
			if page.SessionID == nil {
				page.SessionID = s.ProviderSessionID
			}
			write(w, r, 200, page)
			return
		}
	}

	snap, e := h.fold(r.Context(), resolved, q.sub)
	if e != nil {
		problem(w, r, e)
		return
	}
	metas := snap.Subagents
	if before != nil {
		metas = nil
	}
	var page transcript.Transcript
	usedWorker := false
	if h.o.Archive != nil && r.Method == http.MethodGet && q.sub == nil && s.Kind == sessionmodel.Agent &&
		s.Archived && s.Status == sessionmodel.Exited && !h.o.Manager.IsLive(id) {
		page, usedWorker = snap.Folded.PageFromArchiveWorker(r.Context(), before, int(q.limit), metas, h.o.Archive)
	}
	if !usedWorker {
		page = snap.Folded.Page(before, int(q.limit), metas)
	}
	if q.sub != nil {
		page.Title = nil
		page.Stats.CostUSD = nil
		page.Stats.DurationMS = nil
		page.Stats.InputTokens = nil
		page.Stats.OutputTokens = nil
		page.Subagents = []transcript.SubagentMeta{}
	}
	if page.SessionID == nil {
		page.SessionID = s.ProviderSessionID
	}
	write(w, r, 200, page)
}

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(raw []byte) (int, error) {
	if w.Header().Get("Content-Length") == "" {
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	}
	return len(raw), nil
}

func parseQuery(w http.ResponseWriter, r *http.Request) (query, bool) {
	return parseQueryFields(w, r, map[string]bool{"before": true, "limit": true, "sub": true}, false)
}
