package libraryhttp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
)

type route struct {
	template, kind, name, provider, allow string
	allowed                               bool
}

func knownTemplate(t string) bool {
	for _, v := range []string{"/api/v1/library/skills", "/api/v1/library/skills/import", "/api/v1/library/skills/{name}", "/api/v1/library/skills/{name}/files", "/api/v1/library/skills/{name}/file", "/api/v1/library/souls", "/api/v1/library/souls/{name}", "/api/v1/library/context", "/api/v1/library/context/{name}", "/api/v1/library/provider-skills", "/api/v1/library/provider-skills/{provider}/{name}", "/api/v1/library/provider-skills/{provider}/{name}/file"} {
		if t == v {
			return true
		}
	}
	return false
}
func lookup(r *http.Request) route {
	tail, ok := strings.CutPrefix(r.URL.EscapedPath(), "/api/v1/library/")
	if !ok {
		return route{}
	}
	parts := strings.Split(tail, "/")
	rt := route{}
	read := r.Method == "GET" || r.Method == "HEAD"
	if len(parts) == 0 {
		return rt
	}
	kind := parts[0]
	switch kind {
	case "skills", "souls", "context", "provider-skills":
	default:
		return rt
	}
	rt.kind = kind
	if len(parts) == 1 {
		rt.template = "/api/v1/library/" + kind
		rt.allow = "GET,HEAD"
		rt.allowed = read
		if kind == "skills" {
			rt.allow += ",POST"
			rt.allowed = read || r.Method == "POST"
		}
		return rt
	}
	if kind == "skills" && len(parts) == 2 && parts[1] == "import" {
		return route{template: "/api/v1/library/skills/import", kind: "import", allow: "POST", allowed: r.Method == "POST"}
	}
	if kind == "provider-skills" {
		if len(parts) != 3 && !(len(parts) == 4 && parts[3] == "file") {
			return route{}
		}
		if parts[1] == "" || parts[2] == "" {
			return route{}
		}
		rt.provider = parts[1]
		rt.name = parts[2]
		rt.template = "/api/v1/library/provider-skills/{provider}/{name}"
		rt.allow = "GET,HEAD"
		rt.allowed = read
		if len(parts) == 4 {
			rt.kind = "provider-file"
			rt.template += "/file"
		}
		return rt
	}
	if len(parts) == 2 && parts[1] != "" {
		rt.name = parts[1]
		rt.template = "/api/v1/library/" + kind + "/{name}"
		rt.allow = "GET,HEAD,PUT,DELETE"
		rt.allowed = read || r.Method == "PUT" || r.Method == "DELETE"
		return rt
	}
	if kind == "skills" && len(parts) == 3 && parts[1] != "" && (parts[2] == "file" || parts[2] == "files") {
		rt.name = parts[1]
		rt.kind = parts[2]
		rt.template = "/api/v1/library/skills/{name}/" + parts[2]
		rt.allow = "GET,HEAD"
		rt.allowed = read
		if rt.kind == "file" {
			rt.allow += ",PUT,DELETE"
			rt.allowed = read || r.Method == "PUT" || r.Method == "DELETE"
		}
		return rt
	}
	return route{}
}

var upsertSchema = httpjson.Schema{Name: "UpsertLibraryEntryReq", Fields: []httpjson.Field{{Name: "body", Kind: httpjson.String, Required: true}}}
var createSchema = httpjson.Schema{Name: "CreateLibrarySkillReq", Fields: []httpjson.Field{{Name: "name", Kind: httpjson.String, Required: true}, {Name: "category", Kind: httpjson.String, Default: true}, {Name: "description", Kind: httpjson.String, Default: true}, {Name: "body", Kind: httpjson.String, Default: true, Nullable: true}}}
var fileSchema = httpjson.Schema{Name: "WriteSkillFileReq", Fields: []httpjson.Field{{Name: "path", Kind: httpjson.String, Required: true}, {Name: "content", Kind: httpjson.String, Required: true}, {Name: "create_only", Kind: httpjson.Bool, Default: true}, {Name: "if_hash", Kind: httpjson.String, Default: true, Nullable: true}}}

func pathPart(w http.ResponseWriter, raw string) (string, bool) {
	v, err := url.PathUnescape(raw)
	if err != nil || !utf8.ValidString(v) {
		httpjson.Text(w, 400, "Invalid URL: Cannot percent-decode invalid UTF-8")
		return "", false
	}
	return v, true
}
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead {
		w = headResponse{w}
	}
	rt := lookup(r)
	if rt.template == "" {
		w.WriteHeader(404)
		return
	}
	if !rt.allowed {
		w.Header().Set("Allow", rt.allow)
		w.WriteHeader(405)
		return
	}
	a, ok := h.admit(w, r, rt.template)
	if !ok {
		return
	}
	if rt.name != "" {
		rt.name, ok = pathPart(w, rt.name)
		if !ok {
			return
		}
	}
	if rt.provider != "" {
		rt.provider, ok = pathPart(w, rt.provider)
		if !ok {
			return
		}
	}
	switch rt.kind {
	case "import":
		h.importSkill(w, r, a)
		return
	case "file":
		h.skillFile(w, r, a, rt.name)
		return
	case "files":
		if h.o.Library.GetSkill(rt.name) == nil {
			problem(w, r, notFound("skill '"+rt.name+"'"))
			return
		}
		write(w, r, 200, h.skillInventory(r.Context(), rt.name))
		return
	case "provider-skills", "provider-file":
		h.provider(w, r, rt)
		return
	}
	if rt.name == "" {
		if r.Method == "POST" {
			h.create(w, r, a)
			return
		}
		switch rt.kind {
		case "skills":
			write(w, r, 200, h.o.Library.ListSkills())
		case "souls":
			write(w, r, 200, h.o.Library.ListSouls())
		case "context":
			write(w, r, 200, h.o.Library.ListContext())
		}
		return
	}
	var body *string
	if r.Method == "PUT" {
		fields, ok := httpjson.Decode(w, r, upsertSchema)
		if !ok {
			return
		}
		body = httpjson.StringField(fields, "body")
	}
	if !isRead(r) {
		if err := requireRoot(r, a); err != nil {
			problem(w, r, err)
			return
		}
	}
	kind := strings.TrimSuffix(rt.kind, "s")
	if rt.kind == "context" {
		kind = "context"
	}
	if r.Method == "DELETE" {
		var err error
		switch rt.kind {
		case "skills":
			err = h.o.Library.DeleteSkill(rt.name)
		case "souls":
			err = h.o.Library.DeleteSoul(rt.name)
		case "context":
			err = h.o.Library.DeleteContext(rt.name)
		}
		if err != nil {
			problem(w, r, invalid("delete "+kind+": "+err.Error()))
			return
		}
		if rt.kind == "skills" {
			if err = h.uninstall(rt.name); err != nil && h.o.Warn != nil {
				h.o.Warn("remove user-level skill copies failed", err)
			}
		}
		w.WriteHeader(204)
		return
	}
	if body != nil {
		var err error
		switch rt.kind {
		case "skills":
			err = h.o.Library.PutSkill(rt.name, *body)
		case "souls":
			err = h.o.Library.PutSoul(rt.name, *body)
		case "context":
			err = h.o.Library.PutContext(rt.name, *body)
		}
		if err != nil {
			problem(w, r, invalid("put "+kind+": "+err.Error()))
			return
		}
	}
	var entry any
	exists := false
	switch rt.kind {
	case "skills":
		v := h.o.Library.GetSkill(rt.name)
		entry = v
		exists = v != nil
	case "souls":
		v := h.o.Library.GetSoul(rt.name)
		entry = v
		exists = v != nil
	case "context":
		v := h.o.Library.GetContext(rt.name)
		entry = v
		exists = v != nil
	}
	if !exists {
		if body != nil {
			problem(w, r, internal(kind+" not found after put"))
		} else {
			problem(w, r, notFound(kind+" '"+rt.name+"'"))
		}
		return
	}
	write(w, r, 200, entry)
}
func (h *handler) create(w http.ResponseWriter, r *http.Request, a auth.Context) {
	fields, ok := httpjson.Decode(w, r, createSchema)
	if !ok {
		return
	}
	if err := requireRoot(r, a); err != nil {
		problem(w, r, err)
		return
	}
	text := func(k string) string {
		if v := httpjson.StringField(fields, k); v != nil {
			return *v
		}
		return ""
	}
	name := text("name")
	if err := h.o.Library.CreateSkill(name, text("category"), text("description"), httpjson.StringField(fields, "body")); err != nil {
		problem(w, r, mapIO("create skill", err))
		return
	}
	entry := h.o.Library.GetSkill(name)
	if entry == nil {
		problem(w, r, internal("skill not found after create"))
		return
	}
	write(w, r, 200, entry)
}
func (h *handler) skillFile(w http.ResponseWriter, r *http.Request, a auth.Context, name string) {
	var path string
	var fields map[string]json.RawMessage
	if r.Method == "PUT" {
		v, ok := httpjson.Decode(w, r, fileSchema)
		if !ok {
			return
		}
		fields = v
		path = *httpjson.StringField(v, "path")
	} else {
		v, ok := query(w, r, "path", true)
		if !ok {
			return
		}
		path = *v
	}
	if !isRead(r) {
		if err := requireRoot(r, a); err != nil {
			problem(w, r, err)
			return
		}
	}
	if r.Method == "DELETE" {
		if err := h.o.Library.DeleteSkillFile(name, path); err != nil {
			problem(w, r, mapIO("delete skill file", err))
			return
		}
		w.WriteHeader(204)
		return
	}
	if r.Method == "PUT" {
		if h.o.Library.GetSkill(name) == nil {
			problem(w, r, notFound("skill '"+name+"'"))
			return
		}
		createOnly := httpjson.BoolField(fields, "create_only")
		var err error
		content := *httpjson.StringField(fields, "content")
		if createOnly != nil && *createOnly {
			err = h.o.Library.CreateSkillFile(name, path, content)
		} else if base := httpjson.StringField(fields, "if_hash"); base != nil {
			written, current, writeErr := h.o.Library.WriteSkillFileIf(name, path, content, *base)
			err = writeErr
			if err == nil && !written {
				status, conflict := core.AsProblem(core.Error{Kind: core.Conflict, Detail: "the file changed since it was opened"})
				write(w, r, status, struct {
					core.Problem
					CurrentHash *string `json:"current_hash"`
				}{conflict, current})
				return
			}
		} else {
			err = h.o.Library.WriteSkillFile(name, path, content)
		}
		if err != nil {
			problem(w, r, mapIO("write skill file", err))
			return
		}
		write(w, r, 200, h.skillInventory(r.Context(), name))
		return
	}
	content, binary, hash, ok := h.o.Library.ReadSkillFileWithHash(name, path)
	if !ok {
		problem(w, r, notFound(fmt.Sprintf("file '%s' in skill '%s'", path, name)))
		return
	}
	write(w, r, 200, struct {
		fileContent
		Hash string `json:"hash"`
	}{fileContent{path, content, binary}, hash})
}
func (h *handler) importSkill(w http.ResponseWriter, r *http.Request, a auth.Context) {
	name, ok := query(w, r, "name", false)
	if !ok {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, httpjson.DefaultBodyLimit+1))
	if err != nil {
		httpjson.Text(w, 400, "Failed to buffer the request body: "+err.Error())
		return
	}
	if len(raw) > httpjson.DefaultBodyLimit {
		httpjson.Text(w, 413, "Failed to buffer the request body: length limit exceeded")
		return
	}
	if err = requireRoot(r, a); err != nil {
		problem(w, r, err)
		return
	}
	if len(raw) == 0 {
		problem(w, r, invalid("empty upload"))
		return
	}
	imported, err := h.o.Library.ImportZIP(raw, name)
	if err != nil {
		problem(w, r, mapIO("import skill", err))
		return
	}
	entry := h.o.Library.GetSkill(imported)
	if entry == nil {
		problem(w, r, internal("skill not found after import"))
		return
	}
	write(w, r, 200, entry)
}

type fileContent struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Binary  bool   `json:"binary"`
}

func mapIO(ctx string, err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return notFound(ctx)
	case errors.Is(err, os.ErrExist):
		return core.Error{Kind: core.Conflict, Detail: ctx + ": already exists"}
	case errors.Is(err, os.ErrInvalid):
		return invalid(ctx + ": " + err.Error())
	default:
		return internal(ctx + ": " + err.Error())
	}
}
func invalid(s string) error  { return core.Error{Kind: core.Invalid, Detail: s} }
func internal(s string) error { return core.Error{Kind: core.Internal, Detail: s} }
func notFound(s string) error { return core.Error{Kind: core.NotFound, Detail: s} }
func problem(w http.ResponseWriter, r *http.Request, err error) {
	status, p := core.AsProblem(err)
	write(w, r, status, p)
}
func write(w http.ResponseWriter, r *http.Request, status int, value any) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		http.Error(w, "internal: response serialization failed", 500)
		return
	}
	raw := bytes.TrimSuffix(b.Bytes(), []byte("\n"))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}

// Source MethodRouter drops HEAD bodies after all extractors/middleware finish;
// applying the wrapper once also covers plain-text path/query rejections.
type headResponse struct{ http.ResponseWriter }

func (w headResponse) Write(raw []byte) (int, error) { return len(raw), nil }
