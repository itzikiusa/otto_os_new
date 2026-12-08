package workflowhttp

import (
	"net/http"

	"otto/internal/auth"
	"otto/internal/workflows"
)

func (h *Handler) steer(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	body, ok := body(w, r, workflows.ParseSteerRequest, false)
	if !ok {
		return
	}
	if !Human(a) {
		problem(w, r, forbidden("a person signed in to Otto must do this — an agent session's, MCP or share credential cannot"))
		return
	}
	run, ok := h.run(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	queued, err := h.o.Service.QueueSteering(r.Context(), run, body.Note, a.EffectiveUser.DisplayName)
	result(w, r, struct {
		Queued []string `json:"queued"`
	}{queued}, err)
}
