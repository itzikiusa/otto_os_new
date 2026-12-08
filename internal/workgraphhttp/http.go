// Package workgraphhttp implements Mission Control's authenticated source routes
// over the real workgraph service. It never substitutes session-only backfill
// for the whole source projector or invents usage totals.
package workgraphhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/workgraph"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Host must be backed by all authoritative parent readers and actual usage.
// SessionProjector intentionally does not implement this whole-feature contract.
// Source best-effort source/usage handling belongs inside the concrete host;
// inability to provide the capability itself must return an explicit error.
type Host interface {
	BackfillWorkspace(context.Context, string) error
	RefreshSessionCosts(context.Context, string) error
	RefreshItemCost(context.Context, string, workgraph.WorkItem) error
}
type Policy interface {
	Authorize(*http.Request, auth.Context, string) error
	Workspace(context.Context, auth.Context, string, auth.Role) error
}
type Options struct {
	Service *workgraph.Service
	Resolve func(*http.Request) (auth.Context, error)
	Policy  Policy
	Host    Host
}
type handler struct{ o Options }

func New(o Options) (http.Handler, error) {
	if o.Service == nil || o.Service.Repo() == nil || o.Resolve == nil || o.Policy == nil {
		return nil, errors.New("workgraph HTTP requires actual service, authentication and request/workspace policy")
	}
	return &handler{o}, nil
}

type route struct{ wid, id, kind, pattern, allow string }

func routeFor(path string) route {
	tail, ok := strings.CutPrefix(path, "/api/v1/workspaces/")
	if !ok {
		return route{}
	}
	parts := strings.Split(tail, "/")
	if len(parts) < 3 || parts[0] == "" || parts[1] != "workgraph" {
		return route{}
	}
	rt := route{wid: parts[0]}
	base := "/api/v1/workspaces/{wid}/workgraph"
	switch {
	case len(parts) == 3:
		rt.kind = parts[2]
		rt.pattern = base + "/" + parts[2]
		switch rt.kind {
		case "summary", "items", "graph":
			rt.allow = "GET,HEAD"
		case "backfill":
			rt.allow = "POST"
		default:
			return route{}
		}
	case len(parts) == 4 && parts[2] == "items" && parts[3] != "":
		rt.id = parts[3]
		rt.kind = "item"
		rt.pattern = base + "/items/{id}"
		rt.allow = "GET,HEAD,PATCH"
	case len(parts) == 5 && parts[3] != "":
		rt.id = parts[3]
		if parts[2] == "items" && (parts[4] == "edges" || parts[4] == "approvals") {
			rt.kind = parts[4]
			rt.pattern = base + "/items/{id}/" + parts[4]
			rt.allow = "POST"
		} else if parts[2] == "approvals" && parts[4] == "decide" {
			rt.kind = "decide"
			rt.pattern = base + "/approvals/{aid}/decide"
			rt.allow = "POST"
		} else {
			return route{}
		}
	default:
		return route{}
	}
	return rt
}
func knownTemplate(t string) bool {
	for _, suffix := range []string{"summary", "items", "graph", "items/{id}", "items/{id}/edges", "items/{id}/approvals", "approvals/{aid}/decide", "backfill"} {
		if t == "/api/v1/workspaces/{wid}/workgraph/"+suffix {
			return true
		}
	}
	return false
}
func write(w http.ResponseWriter, r *http.Request, status int, value any) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(value); e != nil {
		httpjson.Text(w, 500, "internal: response serialization failed")
		return
	}
	raw := bytes.TrimSuffix(out.Bytes(), []byte("\n"))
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
func respond(w http.ResponseWriter, r *http.Request, v any, e error) {
	if e != nil {
		problem(w, r, e)
	} else {
		write(w, r, 200, v)
	}
}

type headResponse struct{ http.ResponseWriter }

func (w headResponse) Write(b []byte) (int, error) { return len(b), nil }
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headResponse{w}
	}
	rt := routeFor(r.URL.EscapedPath())
	if rt.pattern == "" {
		w.WriteHeader(404)
		return
	}
	allowed := false
	for _, m := range strings.Split(rt.allow, ",") {
		if m == r.Method {
			allowed = true
		}
	}
	if !allowed {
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
		problem(w, r, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"})
		return
	}
	if e = h.o.Policy.Authorize(r, a, rt.pattern); e != nil {
		problem(w, r, e)
		return
	}
	// Concrete source policy checks Scope between credential guards and grants.
	// Retain the same fence for custom policy implementations as well.
	if e = scopeError(a); e != nil {
		problem(w, r, e)
		return
	}
	for _, param := range []struct {
		key   string
		value *string
	}{{"wid", &rt.wid}, {"id", &rt.id}} {
		if *param.value == "" {
			continue
		}
		decoded, e := url.PathUnescape(*param.value)
		if e != nil || !utf8.ValidString(decoded) {
			key := param.key
			if rt.kind == "decide" && key == "id" {
				key = "aid"
			}
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+key+"`")
			return
		}
		*param.value = decoded
	}
	h.serve(w, r, rt, a)
}
func dependencyError() error {
	return core.Error{Kind: core.Conflict, Detail: "workgraph full backfill and usage host is not configured"}
}
func (h *handler) serve(w http.ResponseWriter, r *http.Request, rt route, a auth.Context) {
	var filter workgraph.MissionFilter
	var fields map[string]json.RawMessage
	var ok bool
	if rt.kind == "items" || rt.kind == "graph" {
		filter, ok = parseQuery(w, r)
		if !ok {
			return
		}
	}
	var schema *httpjson.Schema
	switch rt.kind {
	case "item":
		if r.Method == "PATCH" {
			schema = &patchSchema
		}
	case "edges":
		schema = &edgeSchema
	case "approvals":
		schema = &approvalSchema
	case "decide":
		schema = &decideSchema
	}
	if schema != nil {
		fields, ok = httpjson.Decode(w, r, *schema)
		if !ok {
			return
		}
	}
	role := auth.Editor
	if r.Method == "GET" || r.Method == "HEAD" {
		role = auth.Viewer
	}
	if e := h.o.Policy.Workspace(r.Context(), a, rt.wid, role); e != nil {
		problem(w, r, e)
		return
	}
	ctx := r.Context()
	repo := h.o.Service.Repo()
	switch rt.kind {
	case "summary":
		v, e := repo.Summary(ctx, rt.wid)
		respond(w, r, v, e)
	case "items":
		v, e := repo.ListItems(ctx, rt.wid, filter)
		respond(w, r, v, e)
	case "graph":
		v, e := repo.Graph(ctx, rt.wid, filter)
		respond(w, r, v, e)
	case "item":
		if r.Method != "PATCH" {
			item, e := repo.GetItem(ctx, rt.wid, rt.id)
			if e != nil {
				problem(w, r, e)
				return
			}
			if item.Kind == workgraph.KindSession || item.Kind == workgraph.KindExternalTrigger {
				if h.o.Host == nil {
					problem(w, r, dependencyError())
					return
				}
				if e = h.o.Host.RefreshItemCost(ctx, rt.wid, item); e != nil {
					problem(w, r, e)
					return
				}
			}
			v, e := repo.ItemDetail(ctx, rt.wid, rt.id)
			respond(w, r, v, e)
			return
		}
		var risk *workgraph.RiskLevel
		if raw := httpjson.StringField(fields, "risk_level"); raw != nil {
			parsed, valid := workgraph.ParseRiskLevel(*raw)
			if !valid {
				problem(w, r, core.Error{Kind: core.Invalid, Detail: "bad risk_level '" + *raw + "'"})
				return
			}
			risk = &parsed
		}
		v, e := h.o.Service.PatchItem(ctx, rt.wid, rt.id, risk, httpjson.StringField(fields, "goal"), httpjson.StringField(fields, "result_summary"))
		respond(w, r, v, e)
	case "edges":
		to, raw := *httpjson.StringField(fields, "to_item_id"), *httpjson.StringField(fields, "relation")
		relation, valid := workgraph.ParseEdgeRelation(raw)
		if !valid {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "bad relation '" + raw + "'"})
			return
		}
		if _, e := repo.GetItem(ctx, rt.wid, rt.id); e != nil {
			problem(w, r, e)
			return
		}
		if _, e := repo.GetItem(ctx, rt.wid, to); e != nil {
			problem(w, r, e)
			return
		}
		v, e := h.o.Service.AddEdgeEmit(ctx, rt.wid, rt.id, to, relation, workgraph.ActorUser)
		respond(w, r, v, e)
	case "approvals":
		if _, e := repo.GetItem(ctx, rt.wid, rt.id); e != nil {
			problem(w, r, e)
			return
		}
		v, e := h.o.Service.RequestApproval(ctx, rt.wid, rt.id, httpjson.StringField(fields, "reason"), a.EffectiveUser.ID)
		respond(w, r, v, e)
	case "decide":
		raw := *httpjson.StringField(fields, "decision")
		var status workgraph.ApprovalStatus
		switch raw {
		case "approved", "approve":
			status = workgraph.ApprovalApproved
		case "rejected", "reject":
			status = workgraph.ApprovalRejected
		default:
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "decision must be approved|rejected, got '" + raw + "'"})
			return
		}
		v, e := h.o.Service.DecideApproval(ctx, rt.wid, rt.id, status, a.EffectiveUser.ID, httpjson.StringField(fields, "note"))
		respond(w, r, v, e)
	case "backfill":
		if h.o.Host == nil {
			problem(w, r, dependencyError())
			return
		}
		if e := h.o.Host.BackfillWorkspace(ctx, rt.wid); e != nil {
			problem(w, r, e)
			return
		}
		if e := h.o.Host.RefreshSessionCosts(ctx, rt.wid); e != nil {
			problem(w, r, e)
			return
		}
		summary, e := repo.Summary(ctx, rt.wid)
		respond(w, r, struct {
			OK      bool                     `json:"ok"`
			Summary workgraph.MissionSummary `json:"summary"`
		}{true, summary}, e)
	}
}

var patchSchema = httpjson.Schema{Name: "WorkItemPatch", Fields: []httpjson.Field{{Name: "risk_level", Kind: httpjson.String, Nullable: true}, {Name: "goal", Kind: httpjson.String, Nullable: true}, {Name: "result_summary", Kind: httpjson.String, Nullable: true}}}
var edgeSchema = httpjson.Schema{Name: "EdgeReq", Fields: []httpjson.Field{{Name: "to_item_id", Kind: httpjson.String, Required: true}, {Name: "relation", Kind: httpjson.String, Required: true}}}
var approvalSchema = httpjson.Schema{Name: "ApprovalReq", Fields: []httpjson.Field{{Name: "reason", Kind: httpjson.String, Nullable: true}}}
var decideSchema = httpjson.Schema{Name: "DecideReq", Fields: []httpjson.Field{{Name: "decision", Kind: httpjson.String, Required: true}, {Name: "note", Kind: httpjson.String, Nullable: true}}}
