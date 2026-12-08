package vault

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"strconv"
	"strings"
	"unicode/utf8"
)

const textJSONBodyLimit = MaxFTSBytes*6 + 64*1024

type HTTPOptions struct {
	Engine  *Engine
	Resolve func(*http.Request) (auth.Context, error)
	Policy  HTTPPolicy
}
type vaultHTTP struct{ o HTTPOptions }

func NewHTTP(o HTTPOptions) (http.Handler, error) {
	if o.Engine == nil || o.Resolve == nil || o.Policy == nil {
		return nil, errors.New("Vault HTTP requires real engine, authentication and request/workspace policy")
	}
	return &vaultHTTP{o}, nil
}

type vaultRoute struct{ ws, id, entry, kind, pattern, allow string }

func matchVaultRoute(path string) vaultRoute {
	const prefix = "/api/v1/workspaces/"
	tail, ok := strings.CutPrefix(path, prefix)
	if !ok {
		return vaultRoute{}
	}
	p := strings.Split(tail, "/")
	if len(p) < 3 || p[0] == "" || p[1] != "vault" || p[2] != "vaults" {
		return vaultRoute{}
	}
	rt := vaultRoute{ws: p[0]}
	base := prefix + "{ws}/vault/vaults"
	if len(p) == 3 {
		rt.kind = "collection"
		rt.pattern = base
		rt.allow = "GET,HEAD,POST"
		return rt
	}
	if p[3] == "" {
		return vaultRoute{}
	}

	rt.id = p[3]
	rt.pattern = base + "/{id}"
	if len(p) == 4 {
		rt.kind = "vault"
		rt.allow = "PATCH,DELETE"
		return rt
	}
	if len(p) == 5 {
		rt.kind = p[4]
		rt.pattern += "/" + rt.kind
		switch rt.kind {
		case "status", "dir", "asset", "backlinks", "switcher", "tags", "graph", "trash", "history":
			rt.allow = "GET,HEAD"
		case "note":
			rt.allow = "GET,HEAD,PUT,DELETE"
		case "file":
			rt.allow = "PUT"
		case "rescan", "rename", "folder", "search":
			rt.allow = "POST"
		default:
			return vaultRoute{}
		}
		return rt
	}
	if len(p) == 6 && p[4] == "okf" && (p[5] == "validate" || p[5] == "indexes") {
		rt.kind = "okf/" + p[5]
		rt.pattern += "/" + rt.kind
		rt.allow = "POST"
		return rt
	}
	if len(p) == 6 && p[4] == "history" && p[5] != "" {
		rt.kind = "revision"
		rt.entry = p[5]
		rt.pattern += "/history/{entry}"
		rt.allow = "GET,HEAD"
		return rt
	}
	if len(p) == 7 && (p[4] == "history" || p[4] == "trash") && p[5] != "" && p[6] == "restore" {
		rt.kind = p[4] + "/restore"
		rt.entry = p[5]
		rt.pattern += "/" + p[4] + "/{entry}/restore"
		rt.allow = "POST"
		return rt
	}
	return vaultRoute{}
}
func vaultJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		httpjson.Text(w, 500, "internal: response serialization failed")
		return
	}
	raw := bytes.TrimSuffix(b.Bytes(), []byte{'\n'})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func vaultProblem(w http.ResponseWriter, r *http.Request, err error) {
	status, p := core.AsProblem(err)
	vaultJSON(w, r, status, p)
}
func vaultRespond(w http.ResponseWriter, r *http.Request, value any, err error) {
	if err != nil {
		vaultProblem(w, r, err)
	} else {
		vaultJSON(w, r, 200, value)
	}
}

type vaultHeadResponse struct{ http.ResponseWriter }

func (w vaultHeadResponse) Write(b []byte) (int, error) { return len(b), nil }
func (h *vaultHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = vaultHeadResponse{w}
	}
	rt := matchVaultRoute(r.URL.EscapedPath())
	if rt.pattern == "" {
		w.WriteHeader(404)
		return
	}
	found := false
	for _, m := range strings.Split(rt.allow, ",") {
		found = found || m == r.Method
	}
	if !found {
		w.Header().Set("Allow", rt.allow)
		w.WriteHeader(405)
		return
	}
	a, err := h.o.Resolve(r)
	if err != nil {
		vaultProblem(w, r, err)
		return
	}
	if a.MCPOnly {
		vaultProblem(w, r, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"})
		return
	}
	if a.Scope != nil {
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		vaultProblem(w, r, core.Error{Kind: core.Forbidden, Detail: detail})
		return
	}
	if err = h.o.Policy.Authorize(r, a, rt.pattern); err != nil {
		vaultProblem(w, r, err)
		return
	}
	for _, field := range []struct {
		name string
		dst  *string
	}{{"ws", &rt.ws}, {"id", &rt.id}, {"entry", &rt.entry}} {
		if *field.dst == "" {
			continue
		}
		decoded, e := url.PathUnescape(*field.dst)
		if e != nil || !utf8.ValidString(decoded) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+field.name+"`")
			return
		}
		*field.dst = decoded
	}
	var id int64
	if rt.id != "" {
		id, err = strconv.ParseInt(rt.id, 10, 64)
		if err != nil {
			httpjson.Text(w, 400, "Invalid URL: Cannot parse `"+rt.id+"` to a `i64`")
			return
		}
	}
	var fields map[string]json.RawMessage
	schema := vaultRequestSchema(rt.kind, r.Method)
	if schema != nil {
		limit := httpjson.DefaultBodyLimit
		if rt.kind == "file" {
			limit = textJSONBodyLimit
		}
		var ok bool
		fields, ok = decodeVaultJSON(w, r, *schema, limit)
		if !ok {
			return
		}
	}
	q, ok := parseVaultQuery(w, r, rt.kind)
	if !ok {
		return
	}
	role := auth.Editor
	if r.Method == "GET" || r.Method == "HEAD" || rt.kind == "search" || rt.kind == "okf/validate" {
		role = auth.Viewer
	}
	if err = h.o.Policy.Workspace(r.Context(), a, rt.ws, role); err != nil {
		vaultProblem(w, r, err)
		return
	}
	h.serve(w, r, rt, id, a, fields, q)
}
func decodeVaultJSON(w http.ResponseWriter, r *http.Request, schema httpjson.Schema, limit int) (map[string]json.RawMessage, bool) {
	if limit == httpjson.DefaultBodyLimit {
		return httpjson.Decode(w, r, schema)
	}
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
	out, rejection := httpjson.Parse(raw, schema)
	if rejection != nil {
		httpjson.Text(w, rejection.Status, rejection.Message)
		return nil, false
	}
	return out, true
}
func fieldText(fields map[string]json.RawMessage, key string) string {
	p := httpjson.StringField(fields, key)
	if p == nil {
		return ""
	}
	return *p
}
func (h *vaultHTTP) serve(w http.ResponseWriter, r *http.Request, rt vaultRoute, id int64, a auth.Context, f map[string]json.RawMessage, q map[string]string) {
	e, ctx, ws := h.o.Engine, r.Context(), rt.ws
	noContent := func(err error) {
		if err != nil {
			vaultProblem(w, r, err)
		} else {
			w.WriteHeader(204)
		}
	}
	switch rt.kind {
	case "collection":
		if r.Method == "POST" {
			okf := false
			if b := httpjson.BoolField(f, "okf"); b != nil {
				okf = *b
			}
			v, err := e.RegisterAs(ctx, ws, fieldText(f, "name"), httpjson.StringField(f, "root_path"), okf, a.EffectiveUser.IsRoot)
			vaultRespond(w, r, v, err)
		} else {
			v, err := e.List(ctx, ws)
			vaultRespond(w, r, v, err)
		}
	case "vault":
		if r.Method == "DELETE" {
			noContent(e.Unregister(ctx, ws, id))
		} else {
			v, err := e.Patch(ctx, ws, id, httpjson.StringField(f, "name"), httpjson.BoolField(f, "okf"))
			vaultRespond(w, r, v, err)
		}
	case "rescan":
		if _, err := e.GetScoped(ctx, ws, id); err != nil {
			vaultProblem(w, r, err)
			return
		}
		if err := e.Scan(ctx, id); err != nil {
			vaultProblem(w, r, err)
			return
		}
		v, err := e.Status(ctx, ws, id)
		vaultRespond(w, r, v, err)
	case "status":
		v, err := e.Status(ctx, ws, id)
		vaultRespond(w, r, v, err)
	case "dir":
		v, err := e.Dir(ctx, ws, id, q["path"])
		vaultRespond(w, r, v, err)
	case "note":
		switch r.Method {
		case "PUT":
			autosave := false
			if b := httpjson.BoolField(f, "autosave"); b != nil {
				autosave = *b
			}
			v, err := e.WriteNoteOpts(ctx, ws, id, fieldText(f, "path"), fieldText(f, "content"), httpjson.StringField(f, "if_hash"), autosave)
			vaultRespond(w, r, v, err)
		case "DELETE":
			noContent(e.DeleteNote(ctx, ws, id, q["path"]))
		default:
			v, err := e.Note(ctx, ws, id, q["path"])
			vaultRespond(w, r, v, err)
		}
	case "file":
		v, err := e.WriteTextFile(ctx, ws, id, fieldText(f, "path"), fieldText(f, "content"), httpjson.StringField(f, "if_hash"))
		vaultRespond(w, r, v, err)
	case "rename":
		v, err := e.Rename(ctx, ws, id, fieldText(f, "from"), fieldText(f, "to"))
		vaultRespond(w, r, v, err)
	case "folder":
		noContent(e.CreateFolder(ctx, ws, id, fieldText(f, "path")))
	case "backlinks":
		if (q["context_offset"] != "" || q["context_limit"] != "") &&
			q["offset"] == "" && q["limit"] == "" && q["with_total"] == "" {
			offset, _ := strconv.ParseUint(q["context_offset"], 10, 64)
			limit := uint64(backlinksDefaultLimit)
			if raw := q["context_limit"]; raw != "" {
				limit, _ = strconv.ParseUint(raw, 10, 64)
			}
			rows, err := e.BacklinksContextWindow(ctx, ws, id, q["path"], offset, limit)
			vaultRespond(w, r, rows, err)
			return
		}
		offset, _ := strconv.ParseUint(q["offset"], 10, 64)
		limit, _ := strconv.ParseUint(q["limit"], 10, 64)
		page, err := e.BacklinksPage(ctx, ws, id, q["path"], offset, limit)
		if err != nil {
			vaultProblem(w, r, err)
			return
		}
		if q["with_total"] == "true" {
			vaultJSON(w, r, http.StatusOK, page)
			return
		}
		w.Header().Set("x-otto-total", strconv.FormatUint(page.Total, 10))
		vaultJSON(w, r, http.StatusOK, page.Backlinks)
	case "search":
		req := SearchReq{Query: fieldText(f, "query"), Tag: httpjson.StringField(f, "tag"), PathPrefix: httpjson.StringField(f, "path_prefix"), OKFType: httpjson.StringField(f, "okf_type")}
		if raw := f["limit"]; raw != nil {
			_ = json.Unmarshal(raw, &req.Limit)
		}
		v, err := e.Search(ctx, ws, id, req)
		vaultRespond(w, r, v, err)
	case "switcher":
		v, err := e.Switcher(ctx, ws, id, q["q"])
		vaultRespond(w, r, v, err)
	case "tags":
		v, err := e.Tags(ctx, ws, id)
		vaultRespond(w, r, v, err)
	case "graph":
		opts := GraphOpts{Mode: q["mode"]}
		if p, ok := q["path"]; ok {
			opts.Path = &p
		}
		opts.Depth, _ = strconv.ParseUint(q["depth"], 10, 64)
		opts.EdgeBudget, _ = strconv.ParseUint(q["edge_budget"], 10, 64)
		opts.Tags = q["tags"] == "true"
		opts.Reserved = q["reserved"] == "true"
		opts.Ghosts = q["ghosts"] == "true"
		if p, ok := q["orphans"]; ok {
			b := p == "true"
			opts.Orphans = &b
		}
		v, err := e.Graph(ctx, ws, id, opts)
		vaultRespond(w, r, v, err)
	case "okf/validate":
		v, err := e.OKFValidate(ctx, ws, id)
		vaultRespond(w, r, v, err)
	case "okf/indexes":
		n, err := e.OKFIndexes(ctx, ws, id)
		vaultRespond(w, r, struct {
			Written int `json:"written"`
		}{n}, err)
	case "trash":
		v, err := e.TrashEntries(ctx, ws, id)
		vaultRespond(w, r, v, err)
	case "trash/restore":
		v, err := e.RestoreTrash(ctx, ws, id, rt.entry, httpjson.StringField(f, "destination"))
		vaultRespond(w, r, struct {
			Path string `json:"path"`
		}{v}, err)
	case "history":
		var path, before *string
		if p, ok := q["path"]; ok && p != "" {
			path = &p
		}
		if p, ok := q["before"]; ok {
			before = &p
		}
		v, err := e.RevisionsPage(ctx, ws, id, path, before)
		vaultRespond(w, r, v, err)
	case "revision":
		v, err := e.Revision(ctx, ws, id, rt.entry)
		vaultRespond(w, r, v, err)
	case "history/restore":
		noContent(e.RestoreRevision(ctx, ws, id, rt.entry, fieldText(f, "version"), fieldText(f, "if_hash")))
	case "asset":
		path, err := e.AssetPath(ctx, ws, id, q["path"])
		if err != nil {
			vaultProblem(w, r, err)
			return
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			vaultProblem(w, r, core.Error{Kind: core.NotFound, Detail: "asset " + q["path"]})
			return
		}
		w.Header().Set("Content-Type", vaultAssetMIME(path))
		w.Header().Set("Cache-Control", "private, max-age=60")
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
		w.WriteHeader(200)
		if r.Method != "HEAD" {
			_, _ = w.Write(raw)
		}
	}
}
