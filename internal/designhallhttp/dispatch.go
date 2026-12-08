package designhallhttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"strings"
)

type jsonRaw = json.RawMessage

func finish(w http.ResponseWriter, status int, v any, e error) {
	if e != nil {
		problem(w, e)
		return
	}
	if status == 204 {
		w.WriteHeader(status)
		return
	}
	respond(w, status, v)
}
func (h *Handler) dispatch(w http.ResponseWriter, r *http.Request, a auth.Context, path string, p map[string]string) {
	switch {
	case strings.Contains(path, "/brand/"):
		h.brand(w, r, a, path, p["id"])
	case strings.HasPrefix(path, "/design/projects"):
		h.projects(w, r, a, p["id"])
	case path == "/design/artifacts" || path == "/design/artifacts/{id}":
		h.artifacts(w, r, a, p["id"])
	case strings.HasSuffix(path, "/content") || strings.HasSuffix(path, "/thumbnail"):
		h.content(w, r, a, path, p)
	case strings.HasSuffix(path, "/versions") || strings.HasSuffix(path, "/restore") || strings.HasSuffix(path, "/approve"):
		h.versions(w, r, a, path, p)
	case path == "/design/links" || strings.Contains(path, "/links"):
		h.links(w, r, a, path, p)
	case path == "/design/search":
		h.search(w, r, a)
	case path == "/design/signals":
		h.signals(w, r, a)
	default:
		h.admin(w, r, a, path)
	}
}
