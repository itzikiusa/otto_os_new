// Package workbenchhttp adapts the source Workbench HTTP contract over the
// application's actual Store and event bus. All operations are synchronous;
// request draining and Store lifetime belong to the application's owner.
package workbenchhttp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"otto/internal/workbench"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Options struct {
	Repository *workbench.Repository
	Store      *state.Store
	Events     *events.Bus
	Resolve    func(*http.Request) (auth.Context, error)
	Guard      func(*http.Request, auth.Context, string) error
}
type Handler struct {
	o     Options
	roles *access.RoleChecker
}

func New(o Options) (*Handler, error) {
	if o.Repository == nil || o.Store == nil || o.Events == nil || o.Resolve == nil || o.Guard == nil || !o.Repository.UsesStore(o.Store) {
		return nil, errors.New("Workbench HTTP requires same actual repository/store, event bus, authentication and host guard")
	}
	return &Handler{o, access.NewRoleChecker(o.Store)}, nil
}

type route struct{ pattern, name, allow string }

var routes = []route{
	{"/api/v1/workspaces/{ws}/workbench/docs", "docs", "GET,HEAD,POST"},
	{"/api/v1/workspaces/{ws}/workbench/docs/{id}", "doc", "GET,HEAD,PATCH,DELETE"},
	{"/api/v1/workspaces/{ws}/workbench/docs/{id}/restore", "restore", "POST"},
	{"/api/v1/workspaces/{ws}/workbench/docs/{id}/revisions", "revisions", "GET,HEAD"},
	{"/api/v1/workspaces/{ws}/workbench/docs/{id}/revisions/{seq}", "revision", "GET,HEAD"},
	{"/api/v1/workspaces/{ws}/workbench/docs/{id}/revisions/{seq}/restore", "revision_restore", "POST"},
	{"/api/v1/workspaces/{ws}/workbench/docs/{id}/diff", "diff", "GET,HEAD"},
	{"/api/v1/workspaces/{ws}/workbench/assets", "assets", "POST"},
	{"/api/v1/workspaces/{ws}/workbench/assets/{id}", "asset", "GET,HEAD"}}

func match(pattern, path string) (map[string]string, bool) {
	want, got := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(want) != len(got) {
		return nil, false
	}
	p := map[string]string{}
	for i, v := range want {
		if strings.HasPrefix(v, "{") {
			if got[i] == "" {
				return nil, false
			}
			p[strings.Trim(v, "{}")] = got[i]
		} else if v != got[i] {
			return nil, false
		}
	}
	return p, true
}
func Handles(path string) bool {
	for _, rt := range routes {
		if _, ok := match(rt.pattern, path); ok {
			return true
		}
	}
	return false
}

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w headWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func write(w http.ResponseWriter, status int, value any) {
	raw, e := orderedjson.Marshal(value)
	if e != nil {
		http.Error(w, "serialize Workbench response", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
func problem(w http.ResponseWriter, e error) { status, p := core.AsProblem(e); write(w, status, p) }

var newSchema = httpjson.Schema{Name: "NewWorkbenchDoc", Fields: []httpjson.Field{{Name: "name", Kind: httpjson.String, Required: true}, {Name: "language", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "content", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "folder", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "tags", Kind: httpjson.Array, Nullable: true, Default: true, Element: &httpjson.Field{Kind: httpjson.String}}, {Name: "pinned", Kind: httpjson.Bool, Nullable: true, Default: true}, {Name: "scope", Kind: httpjson.String, Nullable: true, Default: true}}}
var patchSchema = httpjson.Schema{Name: "WorkbenchPatch", Fields: []httpjson.Field{{Name: "content", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "name", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "language", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "pinned", Kind: httpjson.Bool, Nullable: true, Default: true}, {Name: "folder", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "tags", Kind: httpjson.Array, Nullable: true, Default: true, Element: &httpjson.Field{Kind: httpjson.String}}, {Name: "scope", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "checkpoint", Kind: httpjson.Bool, Default: true}, {Name: "client_id", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "if_hash", Kind: httpjson.String, Nullable: true, Default: true}}}

func decodeBody(w http.ResponseWriter, r *http.Request, s httpjson.Schema, dst any) bool {
	fields, ok := httpjson.DecodeLimit(w, r, s, 8*1024*1024)
	if !ok {
		return false
	}
	raw, e := json.Marshal(fields)
	if e == nil {
		e = json.Unmarshal(raw, dst)
	}
	if e != nil {
		problem(w, core.Error{Kind: core.Internal, Detail: "decode validated Workbench body"})
		return false
	}
	return true
}
func (h *Handler) changed(d workbench.Doc, action string, client *string) {
	_, _ = h.o.Events.Publish(events.WorkbenchDocChanged{WorkspaceID: d.WorkspaceID, UserID: d.OwnerID, DocID: d.ID, Scope: d.Scope, Action: action, Rev: d.Rev, ContentHash: d.ContentHash, UpdatedAt: d.UpdatedAt.RFC3339(), ClientID: client})
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	var rt route
	var p map[string]string
	for _, candidate := range routes {
		if v, ok := match(candidate.pattern, r.URL.EscapedPath()); ok {
			rt = candidate
			p = v
			break
		}
	}
	if rt.name == "" {
		problem(w, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	telemetryrequest.SelectedRoute(r, rt.pattern)
	a, e := h.o.Resolve(r)
	if e != nil {
		problem(w, e)
		return
	}
	if a.EffectiveUser.ID == "" {
		problem(w, core.Error{Kind: core.Unauthorized})
		return
	}
	if e = h.o.Guard(r, a, rt.pattern); e != nil {
		problem(w, e)
		return
	}
	allowed := false
	for _, m := range strings.Split(rt.allow, ",") {
		allowed = allowed || r.Method == m
	}
	if !allowed {
		w.Header().Set("Allow", rt.allow)
		w.WriteHeader(405)
		return
	}
	for _, key := range []string{"ws", "id", "seq"} {
		if raw, ok := p[key]; ok {
			v, e := url.PathUnescape(raw)
			if e != nil || !utf8.ValidString(v) {
				httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+key+"`")
				return
			}
			p[key] = v
		}
	}
	var seq int64
	if raw, ok := p["seq"]; ok {
		seq, e = strconv.ParseInt(raw, 10, 64)
		if e != nil {
			httpjson.Text(w, 400, "Invalid URL: Cannot parse `"+raw+"` to a `i64`")
			return
		}
	}
	ws, id, owner := p["ws"], p["id"], a.EffectiveUser.ID
	method := r.Method
	if method == "HEAD" {
		method = "GET"
	}
	kinds := map[string]string{}
	switch {
	case rt.name == "docs" && method == "GET":
		kinds["trash"] = "bool"
	case rt.name == "doc" && method == "DELETE":
		kinds["permanent"] = "bool"
	case rt.name == "revisions":
		kinds["limit"] = "i64"
		kinds["before_seq"] = "i64"
	case rt.name == "diff":
		kinds["from"] = "i64"
		kinds["to"] = "string"
	}
	q, ok := parseQuery(w, r, kinds)
	if !ok {
		return
	}
	if rt.name == "diff" {
		if _, ok = q.limits["from"]; !ok {
			httpjson.Text(w, 400, "Failed to deserialize query string: missing field `from`")
			return
		}
	}
	var n workbench.NewDoc
	var patch workbench.Patch
	var rawAsset []byte
	if rt.name == "docs" && method == "POST" {
		if !decodeBody(w, r, newSchema, &n) {
			return
		}
	}
	if rt.name == "doc" && method == "PATCH" {
		if !decodeBody(w, r, patchSchema, &patch) {
			return
		}
	}
	if rt.name == "assets" {
		rawAsset, e = io.ReadAll(io.LimitReader(r.Body, int64(workbench.MaxAssetBytes+1025)))
		if e != nil {
			httpjson.Text(w, 400, "Failed to buffer the request body: "+e.Error())
			return
		}
		if len(rawAsset) > workbench.MaxAssetBytes+1024 {
			httpjson.Text(w, 413, "Failed to buffer the request body: length limit exceeded")
			return
		}
	}
	role := auth.Viewer
	if method != "GET" {
		role = auth.Editor
	}
	if e = h.roles.Check(r.Context(), a.EffectiveUser, ws, role); e != nil {
		problem(w, e)
		return
	}
	repo := h.o.Repository
	ctx := r.Context()
	status := 200
	var result any
	switch rt.name {
	case "docs":
		if method == "GET" {
			result, e = repo.List(ctx, ws, owner, q.bools["trash"])
		} else {
			var d workbench.DocFull
			d, e = repo.Create(ctx, ws, owner, n)
			if e == nil {
				h.changed(d.Doc, "created", nil)
				result = d
				status = 201
			}
		}
	case "doc":
		switch method {
		case "GET":
			result, e = repo.Get(ctx, ws, owner, id)
		case "PATCH":
			var d workbench.Doc
			d, e = repo.Update(ctx, ws, owner, id, patch)
			if e == nil {
				h.changed(d, "updated", patch.ClientID)
				result = d
			}
		case "DELETE":
			if q.bools["permanent"] {
				var d workbench.Doc
				d, e = repo.GetMeta(ctx, ws, owner, id)
				if e == nil {
					e = repo.Purge(ctx, ws, owner, id)
				}
				if e == nil {
					h.changed(d, "deleted", nil)
					w.WriteHeader(204)
					return
				}
			} else {
				var d workbench.Doc
				d, e = repo.Trash(ctx, ws, owner, id)
				if e == nil {
					h.changed(d, "trashed", nil)
					result = d
				}
			}
		}
	case "restore":
		var d workbench.Doc
		d, e = repo.Restore(ctx, ws, owner, id)
		if e == nil {
			h.changed(d, "restored", nil)
			result = d
		}
	case "revisions":
		limit := int64(100)
		if v, ok := q.limits["limit"]; ok {
			limit = v
		}
		var before *int64
		if v, ok := q.limits["before_seq"]; ok {
			before = &v
		}
		result, e = repo.ListRevisions(ctx, ws, owner, id, limit, before)
	case "revision":
		result, e = repo.GetRevision(ctx, ws, owner, id, seq)
	case "revision_restore":
		var d workbench.DocFull
		d, e = repo.RestoreRevision(ctx, ws, owner, id, seq)
		if e == nil {
			h.changed(d.Doc, "updated", nil)
			result = d
		}
	case "diff":
		var to *int64
		if s, ok := q.strings["to"]; ok {
			s = strings.TrimSpace(s)
			if s != "" && s != "current" {
				var v int64
				v, e = strconv.ParseInt(s, 10, 64)
				if e != nil {
					problem(w, core.Error{Kind: core.Invalid, Detail: "`to` must be a revision seq or `current`"})
					return
				}
				to = &v
			}
		}
		result, e = repo.Diff(ctx, ws, owner, id, q.limits["from"], to)
	case "assets":
		mime := sniffImage(rawAsset, declaredImageType(r.Header.Get("Content-Type")))
		if mime == "" {
			problem(w, core.Error{Kind: core.Invalid, Detail: "unsupported image (PNG, JPEG, GIF, WebP or SVG)"})
			return
		}
		result, e = repo.PutAsset(ctx, ws, owner, mime, rawAsset)
		status = 201
	case "asset":
		var meta workbench.Asset
		var raw []byte
		meta, raw, e = repo.GetAsset(ctx, ws, owner, id)
		if e == nil {
			w.Header().Set("Content-Type", meta.Mime)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
			w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
			if meta.Mime == "image/svg+xml" {
				w.Header().Set("Content-Security-Policy", "sandbox")
			}
			w.WriteHeader(200)
			_, _ = w.Write(raw)
			return
		}
	}
	if e != nil {
		problem(w, e)
		return
	}
	write(w, status, result)
}
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
func sniffImage(b []byte, declared string) string {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(b, []byte{255, 216, 255}):
		return "image/jpeg"
	case bytes.HasPrefix(b, []byte("GIF87a")) || bytes.HasPrefix(b, []byte("GIF89a")):
		return "image/gif"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	case strings.HasPrefix(declared, "image/svg+xml"):
		prefix := b[:min(len(b), 4096)]
		if utf8.Valid(prefix) && bytes.Contains(prefix, []byte("<svg")) {
			return "image/svg+xml"
		}
	}
	return ""
}

// HeaderValue::to_str accepts visible ASCII and HTAB only. An invalid
// declaration becomes empty; binary image magic remains independently valid.
func declaredImageType(value string) string {
	for _, c := range []byte(value) {
		if (c < 32 && c != '\t') || c >= 127 {
			return ""
		}
	}
	return asciiLower(value)
}
