package k8shttp

import (
	"context"
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/k8s"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"unicode/utf8"
)

type ReadFlights interface {
	Flight(context.Context, string) (func(), error)
}

type ReadsOptions struct {
	RegistryOptions
	Lists     *k8s.ListCache
	Gateways  *k8s.ListGateways
	Dashboard ReadFlights
}
type readsHandler struct {
	registryHandler
	lists     *k8s.ListCache
	gateways  *k8s.ListGateways
	dashboard ReadFlights
}

func NewReads(o ReadsOptions) (http.Handler, error) {
	if e := validOptions(o.Options); e != nil {
		return nil, e
	}
	if o.Store == nil || o.Clusters == nil || o.Lists == nil || o.Gateways == nil || o.Dashboard == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "Kubernetes read HTTP requires store, cluster service and shared list/gateway/dashboard caches"}
	}
	return &readsHandler{registryHandler{handler{o.Options}, o.Store, o.Clusters, k8s.NewAccess(o.Store)}, o.Lists, o.Gateways, o.Dashboard}, nil
}
func matchRead(path string) (key, id, ns, name string) {
	tail, ok := strings.CutPrefix(path, "/api/v1/k8s/clusters/")
	if !ok {
		return
	}
	p := strings.Split(tail, "/")
	if p[0] == "" {
		return
	}
	if len(p) == 2 {
		switch p[1] {
		case "namespaces", "nodes", "resources", "resource", "metrics":
			return p[1], p[0], "", ""
		}
	}
	if len(p) == 5 && p[1] == "pods" && p[2] != "" && p[3] != "" && p[4] == "containers" {
		return "containers", p[0], p[2], p[3]
	}
	return
}
func (h *readsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headResponse{w}
	}
	key, id, ns, name := matchRead(r.URL.EscapedPath())
	if key == "" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	pattern := "/api/v1/k8s/clusters/{id}/" + key
	if key == "containers" {
		pattern = "/api/v1/k8s/clusters/{id}/pods/{ns}/{name}/containers"
	}
	telemetryrequest.SelectedRoute(r, pattern)
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET,HEAD")
		w.WriteHeader(405)
		return
	}
	a, ok := h.admit(w, r, pattern)
	if !ok {
		return
	}
	for _, p := range []struct {
		name  string
		value *string
	}{{"id", &id}, {"ns", &ns}, {"name", &name}} {
		v, e := url.PathUnescape(*p.value)
		if e != nil || !utf8.ValidString(v) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+p.name+"`")
			return
		}
		*p.value = v
	}
	switch key {
	case "namespaces":
		h.namespaces(w, r, a, id)
	case "nodes":
		h.nodes(w, r, a, id)
	case "containers":
		h.containers(w, r, a, id, ns, name)
	case "metrics":
		q, ok := stringQuery(w, r, []string{"ns", "pod"}, nil)
		if !ok {
			return
		}
		h.metrics(w, r, a, id, q)
	case "resources", "resource":
		fields := []string{"kind", "ns", "label", "q"}
		required := []string{"kind"}
		if key == "resource" {
			fields = []string{"kind", "ns", "name", "sections", "uid"}
			required = append(required, "name")
		}
		q, ok := stringQuery(w, r, fields, required)
		if !ok {
			return
		}
		if key == "resources" {
			h.resources(w, r, a, id, q)
		} else {
			h.detail(w, r, a, id, q)
		}
	}
}
func stringQuery(w http.ResponseWriter, r *http.Request, fields, required []string) (map[string]*string, bool) {
	out := map[string]*string{}
	known := map[string]bool{}
	for _, name := range fields {
		known[name] = true
	}
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		name, value, _ := strings.Cut(pair, "=")
		name = formComponent(name)
		if !known[name] {
			continue
		}
		if _, seen := out[name]; seen {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+name+"`")
			return nil, false
		}
		v := formComponent(value)
		out[name] = &v
	}
	for _, name := range required {
		if out[name] == nil {
			httpjson.Text(w, 400, "Failed to deserialize query string: missing field `"+name+"`")
			return nil, false
		}
	}
	return out, true
}
func (h *readsHandler) namespaces(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	if e := h.access.Check(r.Context(), a.EffectiveUser, id, "discover", nil); e != nil {
		problem(w, r, e)
		return
	}
	c, e := h.svc.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	k, e := h.svc.KubectlFor(r.Context(), c)
	if e != nil {
		problem(w, r, e)
		return
	}
	rows, e := k8s.NamespacesFor(r.Context(), k)
	if e != nil {
		if len(c.KnownNamespaces) == 0 {
			problem(w, r, e)
			return
		}
		rows = []k8s.NamespaceRow{}
	}
	for _, known := range c.KnownNamespaces {
		found := false
		for _, row := range rows {
			if row.Name == known {
				found = true
				break
			}
		}
		if !found {
			rows = append(rows, k8s.NamespaceRow{Name: known})
		}
	}
	names := make([]string, len(rows))
	for i, row := range rows {
		names[i] = row.Name
	}
	visible, e := h.access.NamespacesAllowingAny(r.Context(), a.EffectiveUser, id, []string{"workloads_view", "resources_view", "secrets_view", "logs", "metrics", "exec", "apply", "scale", "restart", "delete"}, names)
	if e != nil {
		problem(w, r, e)
		return
	}
	out := []k8s.NamespaceRow{}
	for i, row := range rows {
		if visible[i] {
			out = append(out, row)
		}
	}
	write(w, r, 200, map[string]any{"namespaces": out})
}
func (h *readsHandler) nodes(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	if e := h.access.Check(r.Context(), a.EffectiveUser, id, "resources_view", nil); e != nil {
		problem(w, r, e)
		return
	}
	c, e := h.svc.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	caps := h.svc.CachedCapabilities(r.Context(), c)
	k, e := h.svc.KubectlFor(r.Context(), c)
	if e != nil {
		problem(w, r, e)
		return
	}
	metrics := false
	if caps.MetricsServer {
		metrics, e = h.access.Allowed(r.Context(), a.EffectiveUser, id, "metrics", nil)
		if e != nil {
			problem(w, r, e)
			return
		}
	}
	rows, e := k8s.NodesFor(r.Context(), k, metrics)
	response(w, r, 200, map[string]any{"nodes": rows}, e)
}
func (h *readsHandler) containers(w http.ResponseWriter, r *http.Request, a auth.Context, id, ns, name string) {
	if e := k8s.ValidateName("namespace", ns); e != nil {
		problem(w, r, e)
		return
	}
	if e := k8s.ValidateName("pod", name); e != nil {
		problem(w, r, e)
		return
	}
	allowed := false
	for _, op := range []string{"logs", "exec", "workloads_view"} {
		yes, e := h.access.Allowed(r.Context(), a.EffectiveUser, id, op, &ns)
		if e != nil {
			problem(w, r, e)
			return
		}
		allowed = allowed || yes
	}
	if !allowed {
		problem(w, r, forbidden("pod container access is not granted"))
		return
	}
	c, e := h.svc.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	k, e := h.svc.KubectlFor(r.Context(), c)
	if e != nil {
		problem(w, r, e)
		return
	}
	rows, e := k8s.Containers(r.Context(), k, ns, name)
	response(w, r, 200, map[string]any{"containers": rows}, e)
}
func (h *readsHandler) metrics(w http.ResponseWriter, r *http.Request, a auth.Context, id string, q map[string]*string) {
	if e := h.access.Check(r.Context(), a.EffectiveUser, id, "metrics", q["ns"]); e != nil {
		problem(w, r, e)
		return
	}
	c, e := h.svc.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	k, e := h.svc.KubectlFor(r.Context(), c)
	if e != nil {
		problem(w, r, e)
		return
	}
	pods, available, e := k8s.Metrics(r.Context(), k, q["ns"], q["pod"])
	response(w, r, 200, map[string]any{"pods": pods, "available": available}, e)
}
func resourceKind(w http.ResponseWriter, r *http.Request, q map[string]*string) (k8s.Kind, bool) {
	kind, ok := k8s.ParseKind(*q["kind"])
	if !ok {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "unknown kind '" + *q["kind"] + "'"})
	}
	return kind, ok
}
func (h *readsHandler) detail(w http.ResponseWriter, r *http.Request, a auth.Context, id string, q map[string]*string) {
	kind, ok := resourceKind(w, r, q)
	if !ok {
		return
	}
	var scope *string
	if kind.Namespaced() {
		scope = q["ns"]
	}
	if e := h.access.Check(r.Context(), a.EffectiveUser, id, k8s.ReadOperation(kind), scope); e != nil {
		problem(w, r, e)
		return
	}
	name := strings.TrimSpace(*q["name"])
	if name == "" {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "name is required"})
		return
	}
	if e := k8s.ValidateName("object", name); e != nil {
		problem(w, r, e)
		return
	}
	if kind.Namespaced() && (q["ns"] == nil || strings.TrimSpace(*q["ns"]) == "") {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "ns is required for namespaced kinds"})
		return
	}
	sections, e := k8s.ParseResourceDetailSections(q["sections"], q["uid"])
	if e != nil {
		problem(w, r, e)
		return
	}
	c, e := h.svc.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	k, e := h.svc.KubectlFor(r.Context(), c)
	if e != nil {
		problem(w, r, e)
		return
	}
	v, e := k8s.ResourceDetailForSections(r.Context(), k, kind, scope, name, sections)
	response(w, r, 200, v, e)
}
func (h *readsHandler) resources(w http.ResponseWriter, r *http.Request, a auth.Context, id string, q map[string]*string) {
	kind, ok := resourceKind(w, r, q)
	if !ok {
		return
	}
	var scope *string
	if kind.Namespaced() {
		scope = q["ns"]
	}
	if e := h.access.Check(r.Context(), a.EffectiveUser, id, k8s.ReadOperation(kind), scope); e != nil {
		problem(w, r, e)
		return
	}
	c, e := h.svc.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	caps := h.svc.CachedCapabilities(r.Context(), c)
	metrics := false
	if caps.MetricsServer {
		metrics, e = h.access.Allowed(r.Context(), a.EffectiveUser, id, "metrics", q["ns"])
		if e != nil {
			problem(w, r, e)
			return
		}
	}
	key := k8s.ListCacheKey(id, string(kind), scope, q["label"], q["q"], metrics)
	listed := h.lists.Get(key)
	if listed == nil {
		release, e := h.dashboard.Flight(r.Context(), key)
		if e != nil {
			problem(w, r, e)
			return
		}
		defer release()
		listed = h.lists.Get(key)
		if listed == nil {
			k, e := h.svc.KubectlFor(r.Context(), c)
			if e != nil {
				problem(w, r, e)
				return
			}
			lease := h.gateways.Get(r.Context(), c.ID, k)
			var gateway k8s.Gateway
			if lease != nil {
				defer lease.Close()
				gateway = lease
			}
			items, hasMetrics, e := k8s.ListResources(r.Context(), k, gateway, kind, q["ns"], q["label"], q["q"], metrics)
			if e != nil {
				problem(w, r, e)
				return
			}
			listed = k8s.BuildListed(string(kind), items, hasMetrics)
			h.lists.Put(key, listed)
		}
	}
	h.lists.TouchThrottled(r.Context(), h.svc.Repo(), id)
	w.Header().Set("ETag", `"`+listed.Version+`"`)
	if value := r.Header.Get("If-None-Match"); asciiHeader(value) && k8s.ListETagMatches(value, listed.Version) {
		w.WriteHeader(304)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(listed.Body)))
	w.WriteHeader(200)
	_, _ = w.Write([]byte(listed.Body))
}
func asciiHeader(s string) bool {
	for _, b := range []byte(s) {
		if b != '\t' && (b < 32 || b > 126) {
			return false
		}
	}
	return true
}
