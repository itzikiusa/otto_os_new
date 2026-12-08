package producthttp

import (
	"net/http"
	"otto/internal/auth"
)

func (h *Handler) deleteStory(w http.ResponseWriter, r *http.Request, a auth.Context, sid string) {
	ctx := r.Context()
	story, e := h.o.Repository.GetStory(ctx, sid)
	if e == nil {
		e = h.roles.Check(ctx, a.EffectiveUser, story.WorkspaceID, auth.Editor)
	}
	if e == nil {
		e = h.o.Deleter.Delete(ctx, sid)
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
