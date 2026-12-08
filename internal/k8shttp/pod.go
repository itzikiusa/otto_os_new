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

type PodActionsOptions struct {
	ActionsOptions
	PodHTTP *k8s.PodHTTPService
}
type podHandler struct {
	actionsHandler
	runtime *k8s.PodHTTPService
	repo    *k8s.PodActionsRepo
}

func NewPodActions(o PodActionsOptions) (http.Handler, error) {
	h, e := NewActions(o.ActionsOptions)
	if e != nil {
		return nil, e
	}
	if o.PodHTTP == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "Kubernetes pod HTTP requires actual pod HTTP runtime"}
	}
	return &podHandler{*h.(*actionsHandler), o.PodHTTP, k8s.NewPodActionsRepo(o.Store)}, nil
}
func matchPod(path string) (id, key, actionID, allow string) {
	tail, ok := strings.CutPrefix(path, "/api/v1/k8s/clusters/")
	if !ok {
		return
	}
	p := strings.Split(tail, "/")
	if len(p) < 2 || p[0] == "" {
		return
	}
	if len(p) == 2 {
		switch p[1] {
		case "pod-http":
			return p[0], p[1], "", "POST"
		case "pod-actions":
			return p[0], p[1], "", "GET,HEAD,PUT"
		}
	}
	if len(p) == 3 && p[1] == "pod-actions" && p[2] != "" {
		return p[0], p[1], p[2], "DELETE"
	}
	return
}
func (h *podHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headResponse{w}
	}
	id, key, actionID, allow := matchPod(r.URL.EscapedPath())
	if key == "" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	pattern := "/api/v1/k8s/clusters/{id}/" + key
	if actionID != "" {
		pattern += "/{action_id}"
	}
	telemetryrequest.SelectedRoute(r, pattern)
	if !methodAllowed(allow, r.Method) {
		w.Header().Set("Allow", allow)
		w.WriteHeader(405)
		return
	}
	a, ok := h.admit(w, r, pattern)
	if !ok {
		return
	}
	for _, p := range []struct {
		key   string
		value *string
	}{{"id", &id}, {"action_id", &actionID}} {
		s, e := url.PathUnescape(*p.value)
		if e != nil || !utf8.ValidString(s) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+p.key+"`")
			return
		}
		*p.value = s
	}
	if key == "pod-http" {
		h.runPod(w, r, a, id)
		return
	}
	switch r.Method {
	case "GET", "HEAD":
		h.listPodActions(w, r, a, id)
	case "PUT":
		h.savePodAction(w, r, a, id)
	case "DELETE":
		h.deletePodAction(w, r, a, id, actionID)
	}
}

var workloadSchema = httpjson.Schema{Name: "WorkloadRef", Fields: []httpjson.Field{textField("kind", true), textField("name", true)}}

func stringMapField(name string) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.Map, Nullable: true, Element: &httpjson.Field{Kind: httpjson.String}}
}

var podHTTPSchema = httpjson.Schema{Name: "PodHttpReq", Fields: []httpjson.Field{textField("namespace", true), textField("pod", false), {Name: "workload", Kind: httpjson.Struct, Schema: &workloadSchema, Nullable: true}, {Name: "port", Kind: httpjson.Uint32, Required: true}, textField("method", true), textField("path", true), stringMapField("headers"), textField("body", false), {Name: "timeout_ms", Kind: httpjson.Uint64, Nullable: true}, {Name: "max_concurrency", Kind: httpjson.Usize, Nullable: true}, textField("confirm_name", false)}}

func (h *podHandler) runPod(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	var req k8s.PodHTTPRequest
	if !decode(w, r, podHTTPSchema, &req) {
		return
	}
	v, e := k8s.ValidatePodHTTP(req)
	if e != nil {
		problem(w, r, e)
		return
	}
	op := "workloads_view"
	if v.Mutating() {
		op = "exec"
	}
	if e = h.access.Check(r.Context(), a.EffectiveUser, id, op, &v.Namespace); e != nil {
		problem(w, r, e)
		return
	}
	c, e := h.svc.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	detail := map[string]any{"cluster": c.Name, "context": c.ContextName, "environment": c.Environment, "ns": v.Namespace, "pod": req.Pod, "workload": req.Workload, "method": v.Method, "port": v.Port, "path": v.Path, "headers": k8s.RedactPodHTTPHeaders(req.Headers), "body_sha256": k8s.PodHTTPBodySHA256(v.Body)}
	if k8s.PodHTTPNeedsConfirm(c.Environment.String(), v.Mutating(), req.ConfirmName, v.Target.Name) {
		detail["ok"] = false
		detail["error"] = "confirm_required"
		h.audit(r, a, "k8s.pod_http", c.ID, detail)
		write(w, r, 409, core.Problem{Code: "confirm_required", Message: "confirmation required: " + v.Method + " " + v.Path + " on a prod cluster — set confirm_name to \"" + v.Target.Name + "\""})
		return
	}
	k, e := h.svc.KubectlFor(r.Context(), c)
	if e != nil {
		problem(w, r, e)
		return
	}
	out, e := h.runtime.Run(r.Context(), k, c.ID, v)
	h.lists.TouchThrottled(r.Context(), h.svc.Repo(), c.ID)
	if e != nil {
		detail["ok"] = false
		detail["error"] = e.Error()
	} else {
		detail["ok"] = true
		pods := []string{}
		statuses := []any{}
		for _, result := range out.Results {
			pods = append(pods, result.Pod)
			statuses = append(statuses, map[string]any{"pod": result.Pod, "status": result.Status, "via": result.Via, "error": result.Error})
		}
		detail["pods"] = pods
		detail["statuses"] = statuses
	}
	h.audit(r, a, "k8s.pod_http", c.ID, detail)
	response(w, r, 200, out, e)
}

type savePodActionRequest struct {
	ID           *string           `json:"id"`
	Namespace    string            `json:"namespace"`
	WorkloadKind string            `json:"workload_kind"`
	Workload     string            `json:"workload"`
	Name         string            `json:"name"`
	Method       string            `json:"method"`
	Port         uint32            `json:"port"`
	Path         string            `json:"path"`
	Headers      map[string]string `json:"headers"`
	BodyTemplate *string           `json:"body_template"`
}

var savePodActionSchema = httpjson.Schema{Name: "SavePodActionReq", Fields: []httpjson.Field{textField("id", false), textField("namespace", true), textField("workload_kind", true), textField("workload", true), textField("name", true), textField("method", true), {Name: "port", Kind: httpjson.Uint32, Required: true}, textField("path", true), stringMapField("headers"), textField("body_template", false)}}

func optTrim(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.TrimSpace(*p)
	if v == "" {
		return nil
	}
	return &v
}
func (h *podHandler) listPodActions(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	q, ok := stringQuery(w, r, []string{"namespace", "workload_kind", "workload"}, nil)
	if !ok {
		return
	}
	namespace := optTrim(q["namespace"])
	if e := h.access.Check(r.Context(), a.EffectiveUser, id, "discover", nil); e != nil {
		problem(w, r, e)
		return
	}
	filter := k8s.PodActionFilter{Namespace: namespace, Workload: optTrim(q["workload"])}
	if p := optTrim(q["workload_kind"]); p != nil {
		kind, e := k8s.PodHTTPWorkloadKind(*p)
		if e != nil {
			problem(w, r, e)
			return
		}
		s := string(kind)
		filter.WorkloadKind = &s
	}
	rows, e := h.repo.List(r.Context(), id, filter)
	if e != nil {
		problem(w, r, e)
		return
	}
	visible := []k8s.PodAction{}
	seen := map[string]bool{}
	for _, row := range rows {
		yes, exists := seen[row.Namespace]
		if !exists {
			yes, e = h.access.Allowed(r.Context(), a.EffectiveUser, id, "workloads_view", &row.Namespace)
			if e != nil {
				problem(w, r, e)
				return
			}
			seen[row.Namespace] = yes
		}
		if yes {
			visible = append(visible, row)
		}
	}
	write(w, r, 200, map[string]any{"actions": visible})
}
func (h *podHandler) savePodAction(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	var req savePodActionRequest
	if !decode(w, r, savePodActionSchema, &req) {
		return
	}
	namespace := strings.TrimSpace(req.Namespace)
	scope, e := k8s.NamespaceScope(&namespace)
	if e != nil {
		problem(w, r, e)
		return
	}
	if scope == nil {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "namespace is required"})
		return
	}
	kind, e := k8s.PodHTTPWorkloadKind(req.WorkloadKind)
	if e != nil {
		problem(w, r, e)
		return
	}
	workload := strings.TrimSpace(req.Workload)
	if workload == "" || len(workload) > 253 {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "workload is required"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 120 {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "name is required (at most 120 characters)"})
		return
	}
	method, e := k8s.ParsePodHTTPMethod(req.Method)
	if e != nil {
		problem(w, r, e)
		return
	}
	if req.Port == 0 || req.Port > 65535 {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "port must be 1-65535"})
		return
	}
	path := strings.TrimSpace(req.Path)
	if e = k8s.ValidatePodHTTPPath(strings.ReplaceAll(strings.ReplaceAll(path, "{{", ""), "}}", "")); e != nil {
		problem(w, r, e)
		return
	}
	headers := req.Headers
	if headers == nil {
		headers = map[string]string{}
	}
	if _, e = k8s.ValidatePodHTTPHeaders(headers); e != nil {
		problem(w, r, e)
		return
	}
	for name := range headers {
		if k8s.IsPodHTTPSecretHeader(name) {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "saved actions cannot store credential headers (Authorization, Cookie…)"})
			return
		}
	}
	if req.BodyTemplate != nil && len(*req.BodyTemplate) > k8s.PodHTTPMaxRequestBody {
		problem(w, r, core.Error{Kind: core.PayloadTooLarge, Detail: "body template over 1 MiB"})
		return
	}
	if e = h.access.Check(r.Context(), a.EffectiveUser, id, "exec", &namespace); e != nil {
		problem(w, r, e)
		return
	}
	c, e := h.svc.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	actionID := optTrim(req.ID)
	if actionID != nil {
		if old, e := h.repo.Get(r.Context(), c.ID, *actionID); e == nil {
			if e = h.access.Check(r.Context(), a.EffectiveUser, id, "exec", &old.Namespace); e != nil {
				problem(w, r, e)
				return
			}
		}
	}
	body := req.BodyTemplate
	if body != nil && *body == "" {
		body = nil
	}
	out, e := h.repo.Upsert(r.Context(), k8s.UpsertPodAction{ID: actionID, ClusterID: c.ID, Namespace: namespace, WorkloadKind: string(kind), Workload: workload, Name: name, Method: method, Port: uint16(req.Port), Path: path, Headers: headers, BodyTemplate: body, CreatedBy: &a.EffectiveUser.ID})
	if e != nil {
		problem(w, r, e)
		return
	}
	h.audit(r, a, "k8s.pod_action.save", c.ID, map[string]any{"id": out.ID, "ns": out.Namespace, "workload": out.Workload, "name": out.Name, "method": out.Method, "path": out.Path})
	write(w, r, 200, out)
}
func (h *podHandler) deletePodAction(w http.ResponseWriter, r *http.Request, a auth.Context, id, actionID string) {
	if e := h.access.Check(r.Context(), a.EffectiveUser, id, "discover", nil); e != nil {
		problem(w, r, e)
		return
	}
	old, e := h.repo.Get(r.Context(), id, actionID)
	if e != nil {
		problem(w, r, e)
		return
	}
	if e = h.access.Check(r.Context(), a.EffectiveUser, id, "exec", &old.Namespace); e != nil {
		problem(w, r, e)
		return
	}
	if _, e = h.repo.Delete(r.Context(), id, actionID); e != nil {
		problem(w, r, e)
		return
	}
	h.audit(r, a, "k8s.pod_action.delete", id, map[string]any{"id": actionID, "ns": old.Namespace, "workload": old.Workload, "name": old.Name})
	w.WriteHeader(204)
}
