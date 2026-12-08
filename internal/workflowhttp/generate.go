package workflowhttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/workflows"
	"strings"
)

func (h *Handler) generate(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	request, ok := body(w, r, workflows.ParseGenerateRequest, false)
	if !ok {
		return
	}
	if e := h.o.Policy.Workspace(r.Context(), a, p["wid"], auth.Editor); e != nil {
		problem(w, r, e)
		return
	}
	description := strings.TrimSpace(request.Description)
	if description == "" {
		problem(w, r, invalid("description must not be empty"))
		return
	}
	workspace, e := h.o.Workspaces.Get(r.Context(), p["wid"])
	if e != nil {
		problem(w, r, e)
		return
	}
	graph := workflows.GenerateGraph(r.Context(), h.o.Generation, workspace.RootPath, description)
	name := workflows.GeneratedTitle(description)
	if request.Name != nil && strings.TrimSpace(*request.Name) != "" {
		name = strings.TrimSpace(*request.Name)
	}
	workflow, e := h.o.Store.Create(r.Context(), p["wid"], name, description, "", graph, a.EffectiveUser.ID)
	result(w, r, workflow, e)
}
