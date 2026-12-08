package connectionshttp

import (
	"encoding/json"
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/connectionimport"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/state"
	"strings"
	"unicode/utf8"
)

// ImportProvider is implemented only by the existing saved-profile handler. The
// returned HTTP handler borrows its real service, auth and credential lock.
type ImportProvider interface {
	ImportHTTP(string) (http.Handler, error)
	ImportState() *state.Store
}

func (h *handler) ImportState() *state.Store { return h.o.Repo.Pool() }
func (h *handler) ImportHTTP(home string) (http.Handler, error) {
	scanner, e := connectionimport.NewScanner(home)
	if e != nil {
		return nil, e
	}
	return &importHTTP{h: h, scanner: scanner}, nil
}

type importHTTP struct {
	h       *handler
	scanner *connectionimport.Scanner
}

var importSources = []string{"mysql_workbench", "dbeaver", "datagrip", "nosqlbooster"}
var importScanSchema = httpjson.Schema{Name: "ImportScanBody", Fields: []httpjson.Field{{Name: "source", Kind: httpjson.Enum, Required: true, Variants: importSources}}}
var importItemSchema = httpjson.Schema{Name: "ImportCreateItem", Fields: []httpjson.Field{
	{Name: "action", Kind: httpjson.String, Default: true},
	{Name: "target_id", Kind: httpjson.String, Nullable: true, Default: true},
	{Name: "name", Kind: httpjson.String, Required: true},
	{Name: "kind", Kind: httpjson.Enum, Required: true, Variants: kinds},
	{Name: "params", Kind: httpjson.Value, Required: true},
	{Name: "environment", Kind: httpjson.Enum, Nullable: true, Default: true, Variants: []string{"dev", "staging", "prod"}},
	{Name: "read_only", Kind: httpjson.Bool, Nullable: true, Default: true},
}}
var importCreateSchema = httpjson.Schema{Name: "ImportCreateReq", Fields: []httpjson.Field{{Name: "connections", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &importItemSchema}}, {Name: "section_id", Kind: httpjson.String, Nullable: true, Default: true}}}

// HandlesImportHTTP recognizes escaped captures; %2F is a captured ID rather
// than an extra route separator, and invalid UTF-8 is rejected by extraction.
func HandlesImportHTTP(path string) bool {
	p := strings.Split(strings.TrimPrefix(path, "/api/v1/"), "/")
	return strings.HasPrefix(path, "/api/v1/") && len(p) == 5 && p[0] == "workspaces" && p[1] != "" && p[2] == "connections" && p[3] == "import" && (p[4] == "sources" || p[4] == "scan" || p[4] == "create")
}
func (i *importHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !HandlesImportHTTP(r.URL.EscapedPath()) {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	p := strings.Split(strings.TrimPrefix(r.URL.EscapedPath(), "/api/v1/"), "/")
	action := p[4]
	allowed := r.Method == "POST"
	allow := "POST"
	if action == "sources" {
		allowed = r.Method == "GET" || r.Method == "HEAD"
		allow = "GET,HEAD"
	}
	if !allowed {
		w.Header().Set("Allow", allow)
		w.WriteHeader(405)
		return
	}
	h := i.h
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
	cap := "edit"
	if action == "sources" {
		cap = "view"
	}
	if e = h.o.Policy.Feature(r.Context(), a, cap); e != nil {
		problem(w, r, e)
		return
	}
	ws, e := url.PathUnescape(p[1])
	if e != nil || !utf8.ValidString(ws) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(400)
		if r.Method != "HEAD" {
			w.Write([]byte("Invalid URL: Invalid UTF-8 in `id`"))
		}
		return
	}
	var values map[string]json.RawMessage
	if action != "sources" {
		schema := importScanSchema
		if action == "create" {
			schema = importCreateSchema
		}
		var ok bool
		values, ok = httpjson.Decode(w, r, schema)
		if !ok {
			return
		}
	}
	if !a.EffectiveUser.IsRoot || a.EffectiveUser.Disabled {
		problem(w, r, forbidden("root must discover and provision native connection identities"))
		return
	}
	if e = h.o.Policy.Workspace(r.Context(), a, ws, auth.Editor); e != nil {
		problem(w, r, e)
		return
	}
	switch action {
	case "sources":
		out := make([]connectionimport.SourceStatus, 0, 4)
		for _, src := range connectionimport.AllSources() {
			out = append(out, i.scanner.Status(src))
		}
		respond(w, r, out, nil)
	case "scan":
		name, e := serdejson.ParseEnum(values["source"], importSources)
		if e != nil {
			problem(w, r, e)
			return
		}
		respond(w, r, i.scanner.Scan(connectionimport.ImportSource(name)), nil)
	case "create":
		result, e := h.importBatch(r, a, values)
		respond(w, r, result, e)
	}
}

type importFailure struct {
	Name  string `json:"name"`
	Error string `json:"error"`
}
type importResult struct {
	Updated []connectionsrepo.Connection `json:"updated"`
	Skipped []string                     `json:"skipped"`
	Created []connectionsrepo.Connection `json:"created"`
	Failed  []importFailure              `json:"failed"`
}

func (h *handler) importBatch(r *http.Request, a auth.Context, values map[string]json.RawMessage) (importResult, error) {
	result := importResult{Updated: []connectionsrepo.Connection{}, Skipped: []string{}, Created: []connectionsrepo.Connection{}, Failed: []importFailure{}}
	var rawItems []json.RawMessage
	if e := json.Unmarshal(values["connections"], &rawItems); e != nil {
		return result, e
	}
	section := httpjson.StringField(values, "section_id")
	for _, raw := range rawItems {
		item, parseErr := serdejson.Parse(raw, importItemSchema)
		if parseErr != nil {
			return result, parseErr
		}
		name := *httpjson.StringField(item, "name")
		action := "create"
		if s := httpjson.StringField(item, "action"); s != nil {
			action = *s
		}
		if action == "skip" {
			result.Skipped = append(result.Skipped, name)
			continue
		}
		if action != "create" && action != "update" {
			result.Failed = append(result.Failed, importFailure{name, "action must be create, update or skip"})
			continue
		}
		kindName, _ := serdejson.ParseEnum(item["kind"], kinds)
		kind, _ := connectionsrepo.ParseConnectionKind(kindName)
		params, e := orderedjson.Decode(item["params"])
		if e != nil {
			return result, e
		}
		encoded, e := orderedjson.Marshal(params)
		if e != nil {
			return result, e
		}
		req := upsert{Name: name, Kind: kind, Params: encoded, SectionID: section, ReadOnly: httpjson.BoolField(item, "read_only")}
		if raw, ok := item["environment"]; ok && string(raw) != "null" {
			envName, _ := serdejson.ParseEnum(raw, []string{"dev", "staging", "prod"})
			env, _ := connectionsrepo.ParseEnvironment(envName)
			req.Environment = &env
		}
		target := httpjson.StringField(item, "target_id")
		var conn connectionsrepo.Connection
		e = func() error {
			if action == "create" {
				if target != nil {
					return invalid("create must not include target_id")
				}
				var e error
				conn, e = h.create(r.Context(), a, nil, req)
				return e
			}
			if target == nil {
				return invalid("update requires target_id")
			}
			existing, e := h.get(r.Context(), *target)
			if e != nil {
				return e
			}
			if e = h.authorize(r.Context(), a, *target, "configure"); e != nil {
				return e
			}
			if existing.Kind != kind {
				return invalid("import target kind does not match")
			}
			old, _ := paramsMap(existing.Params)
			if old == nil {
				old = map[string]any{}
			}
			fresh, _ := paramsMap(req.Params)
			for k, v := range fresh {
				old[k] = v
			}
			req.Params, e = json.Marshal(old)
			if e != nil {
				return e
			}
			req.FirstCommand = existing.FirstCommand
			if req.SectionID == nil {
				req.SectionID = existing.SectionID
			}
			conn, e = h.update(r.Context(), a, *target, req)
			return e
		}()
		if e != nil {
			result.Failed = append(result.Failed, importFailure{name, e.Error()})
		} else if action == "update" {
			result.Updated = append(result.Updated, conn)
		} else {
			result.Created = append(result.Created, conn)
		}
	}
	return result, nil
}

var _ ImportProvider = (*handler)(nil)
