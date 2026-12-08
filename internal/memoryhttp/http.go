// Package memoryhttp borrows the actual Memory service and source workspace
// authority. It owns no store, detached workers, credentials or local fallback.
package memoryhttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/memory"
	"otto/internal/rustutf8"
	"otto/internal/serdejson"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Options struct {
	Memory  *memory.Service
	Store   *state.Store
	Resolve func(*http.Request) (auth.Context, error)
	Guard   func(*http.Request, auth.Context, string) error
}
type Handler struct {
	o     Options
	roles *access.RoleChecker
}

func New(o Options) (*Handler, error) {
	if o.Memory == nil || o.Store == nil || o.Resolve == nil || o.Guard == nil || !o.Memory.UsesStore(o.Store) {
		return nil, errors.New("Memory HTTP requires same actual service/store, authentication and host guard")
	}
	return &Handler{o, access.NewRoleChecker(o.Store)}, nil
}

type route struct{ pattern, name, allow string }

var routes = []route{
	{"/api/v1/workspaces/{ws}/memory/{mid}/state", "gov-state", "POST"},
	{"/api/v1/workspaces/{ws}/memory/{mid}/forget", "gov-forget", "POST"},
	{"/api/v1/workspaces/{ws}/memory/{mid}/forget/undo", "gov-undo", "POST"},
	{"/api/v1/workspaces/{ws}/memory/merge", "gov-merge", "POST"},
	{"/api/v1/workspaces/{ws}/memory/{mid}/split", "gov-split", "POST"},
	{"/api/v1/workspaces/{ws}/memory/import", "gov-import", "POST"},
	{"/api/v1/workspaces/{ws}/memories", "memories", "GET,HEAD,POST"},
	{"/api/v1/workspaces/{ws}/memories/{id}", "memory", "GET,HEAD,PATCH,DELETE"},
	{"/api/v1/workspaces/{ws}/memories/{id}/links", "links", "GET,HEAD"},
	{"/api/v1/workspaces/{ws}/memory/search", "search", "POST"},
	{"/api/v1/workspaces/{ws}/memory/recall", "recall", "POST"},
	{"/api/v1/workspaces/{ws}/memory/graph", "graph", "GET,HEAD"},
	{"/api/v1/workspaces/{ws}/memory/ingest-text", "ingest", "POST"},
	{"/api/v1/workspaces/{ws}/memory/import-graph", "import", "POST"},
	{"/api/v1/workspaces/{ws}/memory/entities/{id}/graph", "entity", "GET,HEAD"},
}

func match(pattern, path string) (map[string]string, bool) {
	want, got := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(want) != len(got) {
		return nil, false
	}
	params := map[string]string{}
	for i, s := range want {
		if strings.HasPrefix(s, "{") {
			if got[i] == "" {
				return nil, false
			}
			params[strings.Trim(s, "{}")] = got[i]
		} else if s != got[i] {
			return nil, false
		}
	}
	return params, true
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
func write(w http.ResponseWriter, r *http.Request, status int, value any) {
	raw, e := memory.MarshalWire(value)
	if e != nil {
		http.Error(w, "serialize memory response", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	write(w, r, status, p)
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	var rt route
	var params map[string]string
	for _, candidate := range routes {
		if p, ok := match(candidate.pattern, r.URL.EscapedPath()); ok {
			rt = candidate
			params = p
			break
		}
	}
	if rt.name == "" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	telemetryrequest.SelectedRoute(r, rt.pattern)
	allowed := false
	for _, m := range strings.Split(rt.allow, ",") {
		allowed = allowed || m == r.Method
	}

	actor, e := h.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return
	}
	if actor.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if e = h.o.Guard(r, actor, rt.pattern); e != nil {
		problem(w, r, e)
		return
	}
	if !allowed {
		w.Header().Set("Allow", rt.allow)
		w.WriteHeader(405)
		return
	}
	for _, key := range []string{"ws", "id", "mid"} {
		if raw, exists := params[key]; exists {
			value, e := url.PathUnescape(raw)
			if e != nil || !utf8.ValidString(value) {
				httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+key+"`")
				return
			}
			params[key] = value
		}
	}
	ws, id := params["ws"], params["id"]
	if mid, ok := params["mid"]; ok {
		id = mid
	}
	viewer := &actor.EffectiveUser.ID
	if actor.EffectiveUser.IsRoot {
		viewer = nil
	}
	var list memory.ListFilter
	var collection *string
	if rt.name == "memories" && (r.Method == "GET" || r.Method == "HEAD") {
		var ok bool
		list, ok = listQuery(w, r)
		if !ok {
			return
		}
		list.Viewer = viewer
	}
	if rt.name == "graph" {
		var ok bool
		collection, ok = graphQuery(w, r)
		if !ok {
			return
		}
	}
	var fields map[string]json.RawMessage
	var schema httpjson.Schema
	hasBody := true
	switch {
	case rt.name == "memories" && r.Method == "POST":
		schema = memory.NewMemoryRequestSchema()
	case rt.name == "memory" && r.Method == "PATCH":
		schema = memory.MemoryPatchRequestSchema()
	case rt.name == "search":
		schema = memory.MemoryQueryRequestSchema()
	case rt.name == "recall":
		schema = httpjson.Schema{Name: "RecallReq", Fields: []httpjson.Field{{Name: "story_id", Kind: httpjson.String, Required: true}, {Name: "focus", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "token_budget", Kind: serdejson.Usize, Default: true}}}
	case rt.name == "ingest":
		schema = httpjson.Schema{Name: "IngestTextReq", Fields: []httpjson.Field{{Name: "collection", Kind: httpjson.String, Default: true}, {Name: "path", Kind: httpjson.String, Required: true}, {Name: "content", Kind: httpjson.String, Required: true}}}
	case rt.name == "import":
		graph := memory.GraphifyRequestSchema()
		schema = httpjson.Schema{Name: "ImportGraphReq", Fields: []httpjson.Field{{Name: "collection", Kind: httpjson.String, Default: true}, {Name: "graph", Kind: httpjson.Struct, Schema: &graph, Required: true}}}
	case rt.name == "gov-state":
		schema = httpjson.Schema{Name: "SetStateReq", Fields: []httpjson.Field{{Name: "state", Kind: httpjson.String, Required: true}}}
	case rt.name == "gov-undo":
		schema = httpjson.Schema{Name: "UndoForgetReq", Fields: []httpjson.Field{{Name: "undo_token", Kind: httpjson.String, Required: true}}}
	case rt.name == "gov-merge":
		schema = httpjson.Schema{Name: "MergeReq", Fields: []httpjson.Field{{Name: "ids", Kind: httpjson.Array, Element: &httpjson.Field{Kind: httpjson.String}, Required: true}, {Name: "title", Kind: httpjson.String, Required: true}, {Name: "body", Kind: httpjson.String, Required: true}}}
	case rt.name == "gov-split":
		part := httpjson.Schema{Name: "SplitPart", Fields: []httpjson.Field{{Name: "title", Kind: httpjson.String, Required: true}, {Name: "body", Kind: httpjson.String, Required: true}}}
		schema = httpjson.Schema{Name: "SplitReq", Fields: []httpjson.Field{{Name: "parts", Kind: httpjson.Array, Element: &httpjson.Field{Kind: httpjson.Struct, Schema: &part}, Required: true}}}
	case rt.name == "gov-import":
		schema = httpjson.Schema{Name: "ImportReq", Fields: []httpjson.Field{{Name: "kind", Kind: httpjson.String, Required: true}, {Name: "content", Kind: httpjson.String, Required: true}, {Name: "label", Kind: httpjson.String, Nullable: true, Default: true}}}
	default:
		hasBody = false
	}
	if hasBody {
		var ok bool
		fields, ok = httpjson.Decode(w, r, schema)
		if !ok {
			return
		}
	}
	minimum := auth.Viewer
	if r.Method == "PATCH" || r.Method == "DELETE" || r.Method == "POST" && (rt.name == "memories" || rt.name == "ingest" || rt.name == "import" || strings.HasPrefix(rt.name, "gov-")) {
		minimum = auth.Editor
	}
	if e = h.roles.Check(r.Context(), actor.EffectiveUser, ws, minimum); e != nil {
		problem(w, r, e)
		return
	}
	var result any
	switch rt.name {
	case "memories":
		if r.Method == "POST" {
			var n memory.NewMemory
			if e = memory.DecodeRequestFields(fields, &n); e == nil {
				var rows []memory.Memory
				rows, e = h.o.Memory.Save(r.Context(), ws, actor.EffectiveUser.ID, []memory.NewMemory{n})
				if e == nil {
					result = rows[0]
				}
			}
		} else {
			result, e = h.o.Memory.List(r.Context(), ws, list)
		}
	case "memory":
		if r.Method == "GET" || r.Method == "HEAD" {
			result, e = h.o.Memory.GetVisible(r.Context(), ws, id, viewer)
		} else {
			if _, e = h.o.Memory.GetVisible(r.Context(), ws, id, viewer); e == nil {
				if r.Method == "DELETE" {
					e = h.o.Memory.Forget(r.Context(), ws, id)
					if e == nil {
						w.WriteHeader(204)
						return
					}
				} else {
					var p memory.MemoryPatch
					if e = memory.DecodeRequestFields(fields, &p); e == nil {
						result, e = h.o.Memory.Update(r.Context(), ws, id, p)
					}
				}
			}
		}
	case "links":
		result, e = h.o.Memory.LinksVisible(r.Context(), ws, id, viewer)
	case "search":
		var q memory.MemoryQuery
		if e = memory.DecodeRequestFields(fields, &q); e == nil {
			q.Viewer = viewer
			result, e = h.o.Memory.Search(r.Context(), ws, q)
		}
	case "recall":
		var story string
		_ = json.Unmarshal(fields["story_id"], &story)
		var budget uint64
		if raw := fields["token_budget"]; raw != nil {
			_ = json.Unmarshal(raw, &budget)
		}
		result, e = h.o.Memory.RecallBrief(r.Context(), ws, story, memory.RecallOpts{Focus: httpjson.StringField(fields, "focus"), TokenBudget: budget, Kinds: []string{}, Viewer: viewer})
	case "graph":
		result, e = h.o.Memory.GraphVisible(r.Context(), ws, collection, viewer)
	case "ingest":
		c := "code"
		if v := httpjson.StringField(fields, "collection"); v != nil {
			c = *v
		}
		var path, content string
		_ = json.Unmarshal(fields["path"], &path)
		_ = json.Unmarshal(fields["content"], &content)
		var chunks uint64
		chunks, e = h.o.Memory.IngestText(r.Context(), ws, actor.EffectiveUser.ID, c, path, content)
		result = struct {
			Chunks uint64 `json:"chunks"`
		}{chunks}
	case "import":
		c := "code"
		if v := httpjson.StringField(fields, "collection"); v != nil {
			c = *v
		}
		var graph memory.GraphifyGraph
		if e = memory.DecodeRequest(fields["graph"], &graph); e == nil {
			result, e = h.o.Memory.ImportGraph(r.Context(), ws, actor.EffectiveUser.ID, c, graph)
		}
	case "gov-state", "gov-forget", "gov-undo", "gov-split":
		if _, e = h.o.Memory.GetVisible(r.Context(), ws, id, viewer); e == nil {
			switch rt.name {
			case "gov-state":
				var state string
				_ = json.Unmarshal(fields["state"], &state)
				result, e = h.o.Memory.SetState(r.Context(), ws, id, state)
			case "gov-forget":
				result, e = h.o.Memory.SoftForget(r.Context(), ws, id)
			case "gov-undo":
				var token string
				_ = json.Unmarshal(fields["undo_token"], &token)
				result, e = h.o.Memory.UndoForgetID(r.Context(), ws, id, token)
			case "gov-split":
				var req memory.SplitRequest
				var raw []byte
				raw, e = json.Marshal(fields)
				if e == nil {
					e = json.Unmarshal(raw, &req)
				}
				if e == nil {
					result, e = h.o.Memory.Split(r.Context(), ws, actor.EffectiveUser.ID, id, req)
				}
			}
		}
	case "gov-merge":
		var req memory.MergeRequest
		var raw []byte
		raw, e = json.Marshal(fields)
		if e == nil {
			e = json.Unmarshal(raw, &req)
		}
		if e == nil {
			for _, mid := range req.IDs {
				if _, e = h.o.Memory.GetVisible(r.Context(), ws, mid, viewer); e != nil {
					break
				}
			}
		}
		if e == nil {
			var m memory.Memory
			m, e = h.o.Memory.Merge(r.Context(), ws, actor.EffectiveUser.ID, req)
			result = memory.MergeResponse{Memory: m}
		}
	case "gov-import":
		var req memory.ImportRequest
		var raw []byte
		raw, e = json.Marshal(fields)
		if e == nil {
			e = json.Unmarshal(raw, &req)
		}
		if e == nil {
			result, e = h.o.Memory.ImportGoverned(r.Context(), ws, actor.EffectiveUser.ID, req)
		}
	case "entity":
		var links []memory.MemoryLink
		var neighbors []memory.Memory
		links, neighbors, e = h.o.Memory.EntityGraphVisible(r.Context(), ws, id, viewer)
		result = struct {
			Links     []memory.MemoryLink `json:"links"`
			Neighbors []memory.Memory     `json:"neighbors"`
		}{links, neighbors}
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, result)
}
func decodeForm(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == '+' {
			b.WriteByte(' ')
		} else if raw[i] == '%' && i+2 < len(raw) {
			n, e := strconv.ParseUint(raw[i+1:i+3], 16, 8)
			if e == nil {
				b.WriteByte(byte(n))
				i += 2
			} else {
				b.WriteByte(raw[i])
			}
		} else {
			b.WriteByte(raw[i])
		}
	}
	return rustutf8.Lossy([]byte(b.String()))
}
func queryError(w http.ResponseWriter, message string) {
	httpjson.Text(w, 400, "Failed to deserialize query string: "+message)
}
func listQuery(w http.ResponseWriter, r *http.Request) (memory.ListFilter, bool) {
	out := memory.ListFilter{}
	seen := map[string]bool{}
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		k, v, _ := strings.Cut(pair, "=")
		k, v = decodeForm(k), decodeForm(v)
		switch k {
		case "collection", "kind", "story_id", "tag", "include_inactive", "limit":
		default:
			continue
		}
		if seen[k] {
			queryError(w, "duplicate field `"+k+"`")
			return out, false
		}
		seen[k] = true
		switch k {
		case "collection":
			out.Collection = &v
		case "kind":
			out.Kind = &v
		case "story_id":
			out.StoryID = &v
		case "tag":
			out.Tag = &v
		case "include_inactive":
			if v != "true" && v != "false" {
				queryError(w, k+": provided string was not `true` or `false`")
				return out, false
			}
			out.IncludeInactive = v == "true"
		case "limit":
			n, e := strconv.ParseInt(v, 10, 64)
			if e != nil {
				message := "invalid digit found in string"
				if v == "" {
					message = "cannot parse integer from empty string"
				} else if ne, ok := e.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
					message = "number too large to fit in target type"
					if strings.HasPrefix(v, "-") {
						message = "number too small to fit in target type"
					}
				}
				queryError(w, k+": "+message)
				return out, false
			}
			out.Limit = n
		}
	}
	return out, true
}
func graphQuery(w http.ResponseWriter, r *http.Request) (*string, bool) {
	var out *string
	seen := false
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		k, v, _ := strings.Cut(pair, "=")
		if decodeForm(k) != "collection" {
			continue
		}
		if seen {
			queryError(w, "duplicate field `collection`")
			return nil, false
		}
		seen = true
		v = decodeForm(v)
		out = &v
	}
	return out, true
}
