package k8shttp

import (
	"encoding/json"
	"net/http"
	"net/url"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/k8s"
	"otto/internal/serdejson"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"strings"
	"unicode/utf8"
)

type RegistryOptions struct {
	Options
	Store    *state.Store
	Clusters *k8s.ClusterService
}
type registryHandler struct {
	handler
	store  *state.Store
	svc    *k8s.ClusterService
	access *k8s.Access
}

func NewRegistry(o RegistryOptions) (http.Handler, error) {
	if e := validOptions(o.Options); e != nil {
		return nil, e
	}
	if o.Store == nil || o.Clusters == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "Kubernetes registry HTTP requires store and actual cluster service"}
	}
	return &registryHandler{handler{o.Options}, o.Store, o.Clusters, k8s.NewAccess(o.Store)}, nil
}

type registryRoute struct{ pattern, id, key, allow string }

func matchRegistry(path string) registryRoute {
	const p = "/api/v1/k8s/"
	key, ok := strings.CutPrefix(path, p)
	if !ok {
		return registryRoute{}
	}
	switch key {
	case "status", "discover":
		return registryRoute{p + key, "", key, "GET,HEAD"}
	case "install":
		return registryRoute{p + key, "", key, "POST"}
	case "clusters":
		return registryRoute{p + key, "", key, "GET,HEAD,POST"}
	case "clusters/import":
		return registryRoute{p + key, "", "import", "POST"}
	}
	tail, ok := strings.CutPrefix(key, "clusters/")
	if !ok {
		return registryRoute{}
	}
	parts := strings.Split(tail, "/")
	if parts[0] == "" {
		return registryRoute{}
	}
	if len(parts) == 1 {
		return registryRoute{p + "clusters/{id}", parts[0], "cluster", "GET,HEAD,PATCH,DELETE"}
	}
	if len(parts) == 2 {
		switch parts[1] {
		case "test":
			return registryRoute{p + "clusters/{id}/test", parts[0], "test", "POST"}
		case "capabilities":
			return registryRoute{p + "clusters/{id}/capabilities", parts[0], "capabilities", "GET,HEAD"}
		}
	}
	return registryRoute{}
}
func (h *registryHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headResponse{w}
	}
	rt := matchRegistry(r.URL.EscapedPath())
	if rt.pattern == "" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	telemetryrequest.SelectedRoute(r, rt.pattern)
	if !methodAllowed(rt.allow, r.Method) {
		w.Header().Set("Allow", rt.allow)
		w.WriteHeader(405)
		return
	}
	a, ok := h.admit(w, r, rt.pattern)
	if !ok {
		return
	}
	id := rt.id
	if id != "" {
		var e error
		id, e = url.PathUnescape(id)
		if e != nil || !utf8.ValidString(id) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
			return
		}
	}
	switch rt.key {
	case "status":
		h.status(w, r)
	case "install":
		h.install(w, r, a)
	case "discover":
		if e := k8s.RequireSetupAuthority(r.Context(), a.EffectiveUser); e != nil {
			problem(w, r, e)
			return
		}
		v, e := h.svc.Discover(r.Context())
		response(w, r, 200, map[string]any{"contexts": v}, e)
	case "clusters":
		if r.Method == "POST" {
			h.create(w, r, a, false)
		} else {
			h.list(w, r, a)
		}
	case "import":
		h.create(w, r, a, true)
	case "cluster":
		switch r.Method {
		case "GET", "HEAD":
			h.get(w, r, a, id)
		case "PATCH":
			h.patch(w, r, a, id)
		case "DELETE":
			if e := h.access.Check(r.Context(), a.EffectiveUser, id, "configure", nil); e != nil {
				problem(w, r, e)
				return
			}
			if e := h.svc.Delete(r.Context(), id); e != nil {
				problem(w, r, e)
				return
			}
			w.WriteHeader(204)
		}
	case "test", "capabilities":
		h.probe(w, r, a, id, rt.key)
	}
}
func methodAllowed(allow, method string) bool {
	for _, m := range strings.Split(allow, ",") {
		if m == method {
			return true
		}
	}
	return false
}
func response(w http.ResponseWriter, r *http.Request, status int, v any, e error) {
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, status, v)
}
func (h *registryHandler) status(w http.ResponseWriter, r *http.Request) {
	i := h.svc.Installer()
	var kubectl, k9s k8s.ToolStatus
	done := make(chan struct{})
	go func() { kubectl = i.ToolStatus(r.Context(), k8s.KubectlTool, h.svc.DataDir()); close(done) }()
	k9s = i.ToolStatus(r.Context(), k8s.K9sTool, h.svc.DataDir())
	<-done
	write(w, r, 200, map[string]any{"kubectl": kubectl, "k9s": k9s, "install": map[string]any{"kubectl": i.Job(k8s.KubectlTool), "k9s": i.Job(k8s.K9sTool)}})
}
func (h *registryHandler) install(w http.ResponseWriter, r *http.Request, a auth.Context) {
	var req struct {
		Tool k8s.Tool `json:"tool"`
	}
	if !decode(w, r, httpjson.Schema{Name: "InstallReq", Fields: []httpjson.Field{{Name: "tool", Kind: httpjson.Enum, Required: true, Variants: []string{"kubectl", "k9s"}}}}, &req) {
		return
	}
	v, e := h.svc.Installer().Start(req.Tool, h.svc.DataDir())
	if e != nil {
		problem(w, r, e)
		return
	}
	h.audit(r, a, "k8s.install", string(req.Tool), map[string]any{"state": v.State})
	write(w, r, 202, v)
}
func (h *registryHandler) audit(r *http.Request, a auth.Context, action, target string, detail any) {
	b, e := json.Marshal(detail)
	if e != nil {
		return
	}
	raw := json.RawMessage(b)
	_, _ = audit.New(h.store).Insert(r.Context(), audit.NewAuditEntry{UserID: &a.EffectiveUser.ID, Action: action, Target: &target, Detail: &raw})
}
func redact(c *k8s.Cluster) {
	c.KubeconfigPath = nil
	c.ContextName = ""
	c.DefaultNamespace = nil
	c.AWSAccountID = nil
	c.Params = json.RawMessage(`{}`)
	c.Capabilities = nil
	c.CreatedBy = nil
}
func (h *registryHandler) list(w http.ResponseWriter, r *http.Request, a auth.Context) {
	all, e := h.svc.List(r.Context())
	if e != nil {
		problem(w, r, e)
		return
	}
	visible := []k8s.Cluster{}
	for _, c := range all {
		yes, e := h.access.Allowed(r.Context(), a.EffectiveUser, c.ID, "discover", nil)
		if e != nil {
			problem(w, r, e)
			return
		}
		if !yes {
			continue
		}
		yes, e = h.access.CanConfigure(r.Context(), a.EffectiveUser, c.ID)
		if e != nil {
			problem(w, r, e)
			return
		}
		if !yes {
			redact(&c)
		}
		visible = append(visible, c)
	}
	write(w, r, 200, visible)
}
func (h *registryHandler) get(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	if e := h.access.Check(r.Context(), a.EffectiveUser, id, "discover", nil); e != nil {
		problem(w, r, e)
		return
	}
	c, e := h.svc.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	yes, e := h.access.CanConfigure(r.Context(), a.EffectiveUser, id)
	if e != nil {
		problem(w, r, e)
		return
	}
	if !yes {
		redact(&c)
	}
	write(w, r, 200, c)
}
func textField(name string, required bool) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.String, Required: required, Nullable: !required}
}
func clusterFields() []httpjson.Field {
	return []httpjson.Field{textField("name", false), textField("kubeconfig_path", false), textField("context_name", false), textField("default_namespace", false), {Name: "environment", Kind: httpjson.Enum, Nullable: true, Variants: []string{"dev", "staging", "prod"}}, textField("color", false), {Name: "known_namespaces", Kind: httpjson.Array, Nullable: true, Default: true, Element: &httpjson.Field{Kind: httpjson.String}}}
}
func createSchema(importing bool) httpjson.Schema {
	f := clusterFields()
	f[0] = textField("name", true)
	if importing {
		return httpjson.Schema{Name: "ImportK8sClusterReq", Fields: []httpjson.Field{f[0], textField("kubeconfig_yaml", true), f[2], f[3], f[4], f[5]}}
	}
	f[2] = textField("context_name", true)
	source := textField("source", false)
	source.Default = true
	return httpjson.Schema{Name: "UpsertK8sClusterReq", Fields: []httpjson.Field{f[0], source, f[1], f[2], f[3], f[4], f[5], f[6]}}
}

func decode(w http.ResponseWriter, r *http.Request, schema httpjson.Schema, out any) bool {
	m, ok := httpjson.Decode(w, r, schema)
	if !ok {
		return false
	}
	if e := serdejson.ProjectUnitEnums(m, schema); e != nil {
		problem(w, r, core.Error{Kind: core.Internal, Detail: "decode validated Kubernetes request: " + e.Error()})
		return false
	}
	b, e := json.Marshal(m)
	if e == nil {
		e = json.Unmarshal(b, out)
	}
	if e != nil {
		problem(w, r, core.Error{Kind: core.Internal, Detail: "decode validated Kubernetes request: " + e.Error()})
		return false
	}
	return true
}
func (h *registryHandler) create(w http.ResponseWriter, r *http.Request, a auth.Context, importing bool) {
	if importing {
		var req k8s.ImportClusterRequest
		if !decode(w, r, createSchema(true), &req) {
			return
		}
		v, e := h.svc.Import(r.Context(), a.EffectiveUser, req)
		response(w, r, 201, v, e)
	} else {
		var req k8s.UpsertClusterRequest
		if !decode(w, r, createSchema(false), &req) {
			return
		}
		v, e := h.svc.Create(r.Context(), a.EffectiveUser, req)
		response(w, r, 201, v, e)
	}
}
func (h *registryHandler) patch(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	var req k8s.PatchClusterRequest
	if !decode(w, r, httpjson.Schema{Name: "PatchK8sClusterReq", Fields: clusterFields()}, &req) {
		return
	}
	if e := h.access.Check(r.Context(), a.EffectiveUser, id, "configure", nil); e != nil {
		problem(w, r, e)
		return
	}
	v, e := h.svc.Update(r.Context(), id, a.EffectiveUser, req)
	response(w, r, 200, v, e)
}
func (h *registryHandler) probe(w http.ResponseWriter, r *http.Request, a auth.Context, id, key string) {
	refresh := false
	if key == "capabilities" {
		seen := false
		for _, pair := range strings.Split(r.URL.RawQuery, "&") {
			name, value, _ := strings.Cut(pair, "=")
			if formComponent(name) != "refresh" {
				continue
			}
			if seen {
				httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `refresh`")
				return
			}
			seen = true
			switch formComponent(value) {
			case "true":
				refresh = true
			case "false":
			default:
				httpjson.Text(w, 400, "Failed to deserialize query string: refresh: provided string was not `true` or `false`")
				return
			}
		}
	}
	if e := h.access.Check(r.Context(), a.EffectiveUser, id, "discover", nil); e != nil {
		problem(w, r, e)
		return
	}
	c, e := h.svc.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	if key == "capabilities" {
		v, e := h.svc.Capabilities(r.Context(), c, refresh)
		response(w, r, 200, v, e)
		return
	}
	v, e := h.svc.Test(r.Context(), c)
	if e != nil {
		problem(w, r, e)
		return
	}
	can, e := h.access.CanConfigure(r.Context(), a.EffectiveUser, id)
	if e != nil {
		problem(w, r, e)
		return
	}
	if !can {
		if v.OK {
			v.Message = "Connection succeeded"
		} else {
			v.Message = "Connection failed"
		}
	}
	write(w, r, 200, v)
}
