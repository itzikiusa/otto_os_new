package designhallhttp

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
	"strings"
)

type body = map[string]json.RawMessage

func req(name string) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.String, Required: true}
}
func opt(name string) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.String, Nullable: true, Default: true}
}
func val(name string) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.Value, Nullable: true, Default: true}
}
func boolean(name string, nullable bool) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.Bool, Nullable: nullable, Default: true}
}
func schema(name string, f ...httpjson.Field) httpjson.Schema {
	return httpjson.Schema{Name: name, Fields: f}
}

var stringElement = httpjson.Field{Kind: httpjson.String}
var forkSchema = schema("ForkFrom", req("artifact_id"), opt("version_id"))
var createProjectSchema = schema("CreateProjectReq", req("workspace_id"), req("name"), opt("description"), opt("epic_story_id"), opt("swarm_project_id"), opt("brand_kit_id"), val("meta"))
var updateProjectSchema = schema("UpdateProjectReq", opt("name"), opt("description"), opt("epic_story_id"), opt("swarm_project_id"), opt("brand_kit_id"), opt("cover_artifact_id"), boolean("archived", true), val("meta"))
var createSchema = schema("CreateArtifactReq", req("workspace_id"), opt("project_id"), opt("studio"), req("format"), req("title"), httpjson.Field{Name: "tags", Kind: httpjson.Array, Element: &stringElement, Default: true}, val("meta"), opt("content"), opt("content_b64"), opt("story_id"), httpjson.Field{Name: "derived_from", Kind: httpjson.Struct, Schema: &forkSchema, Nullable: true, Default: true}, opt("author_kind"), opt("session_id"), opt("message"))
var updateSchema = schema("UpdateArtifactReq", opt("title"), opt("project_id"), opt("studio"), opt("status"), httpjson.Field{Name: "tags", Kind: httpjson.Array, Element: &stringElement, Nullable: true, Default: true}, val("meta"), opt("thumb_b64"))
var contentSchema = schema("ContentPutReq", opt("content"), opt("content_b64"), opt("base_version"), opt("message"), opt("author_kind"), opt("session_id"), val("provenance"))
var commitSchema = schema("CommitReq", req("message"), opt("content"), opt("content_b64"), opt("base_version"), opt("author_kind"), opt("session_id"), val("provenance"))
var restoreSchema = schema("RestoreReq", opt("base_version"), opt("message"))
var approveSchema = schema("ApproveReq", opt("version_id"))
var linkSchema = schema("CreateLinkReq", req("rel"), req("dst_kind"), req("dst_id"), opt("dst_node"), opt("src_node"), opt("policy"), opt("pinned_version_id"), val("meta"))
var signalSchema = schema("SignalReq", req("artifact_id"), req("kind"), opt("version_id"), opt("actor_kind"), opt("session_id"), val("payload"))
var pruneSchema = schema("PruneReq", opt("artifact_id"), boolean("apply", false), httpjson.Field{Name: "window_secs", Kind: serdejson.Int64, Nullable: true, Default: true})
var autoSchema = schema("AutoTidyReq", httpjson.Field{Name: "enabled", Kind: httpjson.Bool, Required: true})

func str(v body, k string) *string { return httpjson.StringField(v, k) }
func text(v body, k string) string {
	if p := str(v, k); p != nil {
		return *p
	}
	return ""
}
func raw(v body, k string) json.RawMessage {
	b := v[k]
	if string(b) == "null" {
		return nil
	}
	return b
}
func flag(v body, k string) bool { p := httpjson.BoolField(v, k); return p != nil && *p }
func stringsField(v body, k string) *[]string {
	if raw(v, k) == nil {
		return nil
	}
	var s []string
	_ = json.Unmarshal(v[k], &s)
	return &s
}
func media(r *http.Request) bool {
	m, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return e == nil && (m == "application/json" || strings.HasPrefix(m, "application/") && strings.HasSuffix(m, "+json"))
}
func bytesBody(w http.ResponseWriter, r *http.Request, cap int) ([]byte, bool) {
	b, e := io.ReadAll(io.LimitReader(r.Body, int64(cap)+1))
	if e != nil {
		httpjson.Text(w, 400, "Failed to buffer the request body: "+e.Error())
		return nil, false
	}
	if len(b) > cap {
		httpjson.Text(w, 413, "Failed to buffer the request body: length limit exceeded")
		return nil, false
	}
	return b, true
}
func decode(w http.ResponseWriter, r *http.Request, s httpjson.Schema, cap int) (body, bool) {
	if !media(r) {
		httpjson.Text(w, 415, "Expected request with `Content-Type: application/json`")
		return nil, false
	}
	b, ok := bytesBody(w, r, cap)
	if !ok {
		return nil, false
	}
	v, e := httpjson.Parse(b, s)
	if e != nil {
		httpjson.Text(w, e.Status, e.Message)
		return nil, false
	}
	return v, true
}
