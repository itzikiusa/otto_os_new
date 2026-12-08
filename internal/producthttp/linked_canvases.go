package producthttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/canvas"
)

var linkedCanvasRoutes = []route{{"/api/v1/product/stories/{sid}/linked-canvases", "linked-canvases", "GET,HEAD"}}

// CanvasRepository exposes only dependency identity for host composition checks.
// The Handler borrows this exact DAO and never closes or replaces it.
func (h *Handler) CanvasRepository() *canvas.Repo {
	if h == nil {
		return nil
	}
	return h.o.Canvas
}

func (h *Handler) linkedCanvases(w http.ResponseWriter, r *http.Request, actor auth.Context, storyID string) {
	story, err := h.o.Repository.GetStory(r.Context(), storyID)
	if err != nil {
		problem(w, r, err)
		return
	}
	if err = h.roles.Check(r.Context(), actor.EffectiveUser, story.WorkspaceID, auth.Viewer); err != nil {
		problem(w, r, err)
		return
	}
	// Source checks the story workspace only. Do not filter linked scenes by
	// their own workspace or impose an additional Canvas grant/resource fence.
	scenes, err := h.o.Canvas.ListForStory(r.Context(), story.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	write(w, r, http.StatusOK, scenes)
}
