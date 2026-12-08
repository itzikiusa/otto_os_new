package k8shttp

import (
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/k8s"
	"otto/internal/telemetryrequest"
	"strings"
	"unicode/utf8"
)

type ActionsOptions struct {
	RegistryOptions
	Lists *k8s.ListCache
}
type actionsHandler struct {
	registryHandler
	lists *k8s.ListCache
}

func NewActions(o ActionsOptions) (http.Handler, error) {
	if e := validOptions(o.Options); e != nil {
		return nil, e
	}
	if o.Store == nil || o.Clusters == nil || o.Lists == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "Kubernetes action HTTP requires actual store, cluster service and shared list cache"}
	}
	return &actionsHandler{registryHandler{handler{o.Options}, o.Store, o.Clusters, k8s.NewAccess(o.Store)}, o.Lists}, nil
}
func matchAction(path string) (id, key string) {
	tail, ok := strings.CutPrefix(path, "/api/v1/k8s/clusters/")
	if !ok {
		return
	}
	p := strings.Split(tail, "/")
	if len(p) == 2 && p[0] != "" {
		switch p[1] {
		case "exec", "k9s", "actions":
			return p[0], p[1]
		}
	}
	return
}
func (h *actionsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headResponse{w}
	}
	id, key := matchAction(r.URL.EscapedPath())
	if key == "" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	telemetryrequest.SelectedRoute(r, "/api/v1/k8s/clusters/{id}/"+key)
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
		return
	}
	a, ok := h.admit(w, r, "/api/v1/k8s/clusters/{id}/"+key)
	if !ok {
		return
	}
	id, e := url.PathUnescape(id)
	if e != nil || !utf8.ValidString(id) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
		return
	}
	switch key {
	case "actions":
		h.action(w, r, a, id)
	case "exec":
		h.exec(w, r, a, id)
	case "k9s":
		h.k9s(w, r, a, id)
	}
}

var actionSchema = httpjson.Schema{Name: "K8sActionReq", Fields: []httpjson.Field{textField("action", true), textField("kind", true), textField("ns", true), textField("name", true), {Name: "params", Kind: httpjson.Value, Nullable: true}}}
var execSchema = httpjson.Schema{Name: "ExecReq", Fields: []httpjson.Field{textField("workspace_id", true), textField("ns", true), textField("pod", true), textField("container", false), {Name: "command", Kind: httpjson.Array, Nullable: true, Element: &httpjson.Field{Kind: httpjson.String}}}}
var k9sSchema = httpjson.Schema{Name: "K9sReq", Fields: []httpjson.Field{textField("workspace_id", true), textField("ns", false)}}

func (h *actionsHandler) action(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	var req k8s.ActionRequest
	if !decode(w, r, actionSchema, &req) {
		return
	}
	action := strings.TrimSpace(req.Action)
	if action == "" {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "action is required"})
		return
	}
	c, e := h.svc.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	var v k8s.ActionResponse
	e = h.access.CheckAction(r.Context(), a.EffectiveUser, id, req)
	if e == nil {
		e = k8s.CheckActionConfirmation(r.Context(), req, c.Environment)
	}
	if e == nil {
		k, err := h.svc.KubectlFor(r.Context(), c)
		if err != nil {
			problem(w, r, err)
			return
		}
		v, e = k8s.ExecuteActionAuthorized(r.Context(), k, req, h.access, a.EffectiveUser, id)
	}
	h.lists.TouchThrottled(r.Context(), h.svc.Repo(), c.ID)
	h.lists.ForgetCluster(c.ID)
	var errText *string
	ok := v.OK
	if e != nil {
		s := e.Error()
		errText = &s
		ok = false
	}
	h.audit(r, a, "k8s.action."+action, c.ID, map[string]any{"cluster": c.Name, "context": c.ContextName, "environment": c.Environment, "kind": req.Kind, "ns": req.NS, "name": req.Name, "params": req.Params, "ok": ok, "error": errText})
	response(w, r, 200, v, e)
}
func (h *actionsHandler) exec(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	var req k8s.ExecRequest
	if !decode(w, r, execSchema, &req) {
		return
	}
	c, e := h.svc.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	v, e := h.svc.Exec(r.Context(), a.EffectiveUser, c, req)
	if e != nil {
		problem(w, r, e)
		return
	}
	h.lists.TouchThrottled(r.Context(), h.svc.Repo(), c.ID)
	var command *[]string
	if req.Command != nil {
		command = &req.Command
	}
	h.audit(r, a, "k8s.exec", c.ID, map[string]any{"cluster": c.Name, "context": c.ContextName, "ns": req.NS, "pod": req.Pod, "container": req.Container, "command": command, "session_id": v.ID})
	write(w, r, 201, v)
}
func (h *actionsHandler) k9s(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	var req k8s.K9sRequest
	if !decode(w, r, k9sSchema, &req) {
		return
	}
	c, e := h.svc.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	v, e := h.svc.K9s(r.Context(), a.EffectiveUser, c, req)
	if e != nil {
		problem(w, r, e)
		return
	}
	h.lists.TouchThrottled(r.Context(), h.svc.Repo(), c.ID)
	h.audit(r, a, "k8s.k9s", c.ID, map[string]any{"cluster": c.Name, "context": c.ContextName, "ns": req.NS, "session_id": v.ID})
	write(w, r, 201, v)
}
