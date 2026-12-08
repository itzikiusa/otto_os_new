package designhallhttp

import (
	"errors"
	"net/http"
	"otto/internal/core"
	"otto/internal/designassist"
	"otto/internal/httpjson"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
)

// AssistHandler borrows the existing concrete CRUD handler's authentication,
// policy and Design authority. The root owns Runtime and joins it before its
// borrowed services; constructing this router launches no producer/session.
type AssistHandler struct {
	base    *Handler
	runtime *designassist.Runtime
}

func NewAssist(base *Handler, runtime *designassist.Runtime) (*AssistHandler, error) {
	if base == nil || base.o.Service == nil || base.o.Service.Store() == nil || base.o.Resolve == nil || base.o.Policy == nil || !base.o.Policy.UsesStore(base.o.Service.Store().Pool()) || !runtime.UsesDesign(base.o.Service) {
		return nil, errors.New("design assist HTTP requires actual same Design runtime, handler and policy")
	}
	return &AssistHandler{base: base, runtime: runtime}, nil
}

var assistRoutes = []route{
	{"/design/artifacts/{id}/assist", "GET POST"},
	{"/design/artifacts/{id}/variants", "GET POST"},
	{"/design/artifacts/{id}/variants/{version}/accept", "POST"},
	{"/design/learned", "GET"},
	{"/design/learned/extract", "POST"},
}

func (h *AssistHandler) Handles(r *http.Request) bool {
	for _, rt := range assistRoutes {
		if _, ok := match(rt.path, r.URL.EscapedPath()); ok {
			return true
		}
	}
	return false
}
func (h *AssistHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead {
		w = headWriter{w}
	}
	for _, rt := range assistRoutes {
		p, ok := match(rt.path, r.URL.EscapedPath())
		if !ok {
			continue
		}
		telemetryrequest.SelectedRoute(r, "/api/v1"+rt.path)
		accepted := false
		allowed := []string{}
		for _, m := range strings.Fields(rt.methods) {
			allowed = append(allowed, m)
			if m == http.MethodGet {
				allowed = append(allowed, http.MethodHead)
			}
			if r.Method == m || r.Method == http.MethodHead && m == http.MethodGet {
				accepted = true
			}
		}
		if !accepted {
			w.Header().Set("Allow", strings.Join(allowed, ","))
			w.WriteHeader(405)
			return
		}
		a, e := h.base.o.Resolve(r)
		if e != nil {
			problem(w, e)
			return
		}
		if a.EffectiveUser.ID == "" {
			problem(w, core.Error{Kind: core.Unauthorized})
			return
		}
		if e = h.base.o.Policy.admit(r, a, rt.path); e != nil {
			problem(w, e)
			return
		}
		if msg := p["_path_error"]; msg != "" {
			httpjson.Text(w, 400, msg)
			return
		}
		switch rt.path {
		case "/design/artifacts/{id}/assist":
			if readMethod(r) {
				out, e := h.runtime.ListTurns(r.Context(), a.EffectiveUser, p["id"])
				finish(w, 200, out, e)
				return
			}
			v, ok := decode(w, r, assistRequestSchema, 2<<20)
			if !ok {
				return
			}
			out, e := h.runtime.Start(r.Context(), a.EffectiveUser, p["id"], designassist.AssistRequest{Prompt: text(v, "prompt"), Mode: str(v, "mode"), Selection: raw(v, "selection"), References: assistStrings(v, "references"), Provider: str(v, "provider"), Model: str(v, "model")})
			finish(w, 202, out, e)
		case "/design/artifacts/{id}/variants":
			if readMethod(r) {
				out, e := h.runtime.ListVariantRuns(r.Context(), a.EffectiveUser, p["id"])
				finish(w, 200, out, e)
				return
			}
			v, ok := decode(w, r, variantsRequestSchema, 2<<20)
			if !ok {
				return
			}
			var n *uint64
			if raw(v, "n") != nil {
				x, _ := strconv.ParseUint(string(v["n"]), 10, 64)
				n = &x
			}
			out, e := h.runtime.StartVariants(r.Context(), a.EffectiveUser, p["id"], designassist.VariantsRequest{Prompt: text(v, "prompt"), N: n, References: assistStrings(v, "references"), Selection: raw(v, "selection"), Provider: str(v, "provider"), Providers: assistStrings(v, "providers"), Model: str(v, "model"), Directions: assistStrings(v, "directions")})
			finish(w, 202, out, e)
		case "/design/artifacts/{id}/variants/{version}/accept":
			force := false
			// Axum Option<Json> treats a non-JSON content type as absent; JSON media
			// still requires and validates a body, including rejecting JSON null.
			if media(r) {
				v, ok := decode(w, r, variantAcceptSchema, 2<<20)
				if !ok {
					return
				}
				force = flag(v, "force")
			}
			out, e := h.runtime.AcceptVariant(r.Context(), a.EffectiveUser, p["id"], p["version"], force)
			finish(w, 200, out, e)
		case "/design/learned":
			q, ok := getQuery(w, r, "workspace_id")
			if !ok {
				return
			}
			workspace, ok := q["workspace_id"]
			if !ok {
				httpjson.Text(w, 400, "Failed to deserialize query string: missing field `workspace_id`")
				return
			}
			out, e := h.runtime.GetLearned(r.Context(), a.EffectiveUser, workspace)
			finish(w, 200, out, e)
		case "/design/learned/extract":
			v, ok := decode(w, r, learnExtractSchema, 2<<20)
			if !ok {
				return
			}
			out, e := h.runtime.ExtractLearned(r.Context(), a.EffectiveUser, text(v, "workspace_id"))
			finish(w, 200, out, e)
		}
		return
	}
	http.NotFound(w, r)
}
func assistStrings(v body, k string) []string {
	if p := stringsField(v, k); p != nil {
		return *p
	}
	return []string{}
}
func assistArray(k string) httpjson.Field {
	return httpjson.Field{Name: k, Kind: httpjson.Array, Element: &stringElement, Default: true}
}

var assistRequestSchema = schema("DesignAssistReq", req("prompt"), opt("mode"), val("selection"), assistArray("references"), opt("provider"), opt("model"))
var variantsRequestSchema = schema("DesignVariantsReq", req("prompt"), httpjson.Field{Name: "n", Kind: httpjson.Usize, Default: true}, assistArray("references"), val("selection"), opt("provider"), assistArray("providers"), opt("model"), assistArray("directions"))
var variantAcceptSchema = schema("AcceptVariantReq", boolean("force", false))
var learnExtractSchema = schema("LearnExtractReq", req("workspace_id"))
