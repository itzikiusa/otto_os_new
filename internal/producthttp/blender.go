package producthttp

import (
	"fmt"
	"golang.org/x/net/http/httpguts"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
)

var blenderRoutes = []route{{"/api/v1/product/design/blender", "blender-status", "GET,HEAD"}, {"/api/v1/product/design/jobs/{id}", "blender-job", "GET,HEAD"}, {"/api/v1/product/stories/{sid}/design/{aid}/blender-render", "blender-render", "POST"}, {"/api/v1/product/stories/{sid}/design/{aid}/blender-script", "blender-script", "GET,HEAD"}}

func (h *Handler) blender(w http.ResponseWriter, r *http.Request, a auth.Context, name string, p map[string]string) {
	switch name {
	case "blender-status":
		write(w, r, 200, h.o.Blender.Status(r.Context()))
	case "blender-job":
		j, e := h.o.Blender.Job(r.Context(), a.EffectiveUser, p["id"])
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, j)
	case "blender-render":
		id, e := h.o.Blender.Render(r.Context(), a.EffectiveUser, p["sid"], p["aid"])
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 202, struct {
			ID string `json:"id"`
		}{id})
	case "blender-script":
		v, e := h.o.Blender.Script(r.Context(), a.EffectiveUser, p["sid"], p["aid"])
		if e != nil {
			problem(w, r, e)
			return
		}
		disposition := `attachment; filename="` + v.Filename + `"`
		if !httpguts.ValidHeaderFieldValue(disposition) {
			problem(w, r, core.Error{Kind: core.Internal, Detail: "build response: failed to parse header value"})
			return
		}
		w.Header().Set("Content-Type", "text/x-python; charset=utf-8")
		w.Header().Set("Content-Disposition", disposition)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Length", fmt.Sprint(len(v.Python)))
		w.WriteHeader(200)
		if r.Method != "HEAD" {
			_, _ = w.Write([]byte(v.Python))
		}
	}
}
