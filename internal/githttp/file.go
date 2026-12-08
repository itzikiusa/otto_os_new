package githttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
)

func (h *Handler) fileHTTP(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	_, git, ok := h.repo(w, r, a, p["id"], auth.Viewer)
	if !ok {
		return
	}
	query, err := parseQuery(r)
	if err != nil {
		httpjson.Text(w, 400, err.Error())
		return
	}
	resp, err := git.ReadFile(r.Context(), query.Get("path"), query.Get("rev"))
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, resp)
}
