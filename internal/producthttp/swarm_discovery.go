package producthttp

import (
	"errors"
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/productswarm"
	"otto/internal/serdejson"
	"otto/internal/telemetryrequest"
	"strings"
	"unicode/utf8"
)

var swarmDiscoveryRoutes = []route{
	{"/api/v1/product/stories/{sid}/to-swarm", "swarm-handoff", "POST"},
	{"/api/v1/product/stories/{sid}/discover", "swarm-discover", "POST"},
	{"/api/v1/product/stories/{sid}/discovery-runs", "swarm-discovery-list", "GET,HEAD"},
	{"/api/v1/product/discovery-runs/{rid}", "swarm-discovery-detail", "GET,HEAD"},
}

func HandlesSwarmDiscovery(path string) bool {
	for _, rt := range swarmDiscoveryRoutes {
		if _, ok := match(rt.pattern, path); ok {
			return true
		}
	}
	return false
}

type SwarmDiscoveryHandler struct {
	base    *Handler
	service *productswarm.Service
}

func NewSwarmDiscovery(base *Handler, service *productswarm.Service) (*SwarmDiscoveryHandler, error) {
	if base == nil || !service.UsesRepository(base.o.Repository) || !service.UsesService(base.o.Service) {
		return nil, errors.New("Product Swarm HTTP requires the actual shared Product handler and Swarm bridge")
	}
	return &SwarmDiscoveryHandler{base, service}, nil
}
func (h *SwarmDiscoveryHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	var rt route
	var params map[string]string
	for _, candidate := range swarmDiscoveryRoutes {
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
	actor, e := h.base.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return
	}
	if actor.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if e = h.base.o.Guard(r, actor, rt.pattern); e != nil {
		problem(w, r, e)
		return
	}
	allowed := false
	for _, m := range strings.Split(rt.allow, ",") {
		allowed = allowed || m == r.Method
	}
	if !allowed {
		w.Header().Set("Allow", rt.allow)
		w.WriteHeader(405)
		return
	}
	for key, raw := range params {
		v, e := url.PathUnescape(raw)
		if e != nil || !utf8.ValidString(v) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+key+"`")
			return
		}
		params[key] = v
	}
	h.handle(w, r, actor, rt.name, params)
}
func (h *SwarmDiscoveryHandler) handle(w http.ResponseWriter, r *http.Request, a auth.Context, name string, p map[string]string) {
	if name == "swarm-handoff" || name == "swarm-discover" {
		schemaName := "ToSwarmReq"
		if name == "swarm-discover" {
			schemaName = "DiscoverReq"
		}
		fields, ok := httpjson.OptionalDecode(w, r, serdejson.Schema{Name: schemaName, Fields: []serdejson.Field{{Name: "swarm_id", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "name", Kind: serdejson.String, Nullable: true, Default: true}}})
		if !ok {
			return
		}
		req := productswarm.Request{SwarmID: httpjson.StringField(fields, "swarm_id"), Name: httpjson.StringField(fields, "name")}
		if name == "swarm-handoff" {
			value, e := h.service.ToSwarm(r.Context(), a.EffectiveUser, p["sid"], req)
			if e != nil {
				problem(w, r, e)
				return
			}
			write(w, r, 200, value)
			return
		}
		value, e := h.service.Discover(r.Context(), a.EffectiveUser, p["sid"], req)
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, value)
		return
	}
	if name == "swarm-discovery-list" {
		value, e := h.service.List(r.Context(), a.EffectiveUser, p["sid"])
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, value)
		return
	}
	value, e := h.service.Get(r.Context(), a.EffectiveUser, p["rid"])
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, value)
}
