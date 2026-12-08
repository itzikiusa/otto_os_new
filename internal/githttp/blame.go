package githttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"strings"
)

func (h *Handler) blameHTTP(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	_, git, ok := h.repo(w, r, a, p["id"], auth.Viewer)
	if !ok {
		return
	}
	query, err := parseQuery(r)
	if err != nil {
		httpjson.Text(w, 400, err.Error())
		return
	}
	if !query.Has("path") {
		httpjson.Text(w, 400, "Failed to deserialize query string: missing field `path`")
		return
	}
	rev := strings.TrimSpace(query.Get("rev"))
	if rev == "" {
		rev = "HEAD"
	}
	result, err := git.Blame(r.Context(), query.Get("path"), rev)
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, result)
}
