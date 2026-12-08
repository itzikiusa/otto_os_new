package githttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
)

func (h *Handler) stashHTTP(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	req, ok := decode[struct {
		Op  string  `json:"op"`
		SHA *string `json:"sha"`
	}](w, r, httpjson.Schema{Name: "StashReq", Fields: []httpjson.Field{stringField("op", true), stringField("sha", false)}})
	if !ok {
		return
	}
	lock := h.repoLock(p["id"])
	lock.Lock()
	locked := true
	defer func() {
		if locked {
			lock.Unlock()
		}
	}()
	_, git, ok := h.repo(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	var err error
	switch req.Op {
	case "save":
		_, err = git.StashSave(r.Context())
	case "pop":
		_, err = git.StashPop(r.Context())
	case "apply", "drop":
		if req.SHA == nil {
			err = invalid("stash " + req.Op + " requires a sha")
		} else if req.Op == "apply" {
			_, err = git.StashApply(r.Context(), *req.SHA, false)
		} else {
			_, err = git.StashDrop(r.Context(), *req.SHA)
		}
	default:
		err = invalid("bad stash op: " + req.Op)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	lock.Unlock()
	locked = false
	status, err := git.Status(h.lifecycle)
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, status)
}
func (h *Handler) tagPushHTTP(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	req, ok := decode[struct {
		Name string `json:"name"`
	}](w, r, httpjson.Schema{Name: "PushTagReq", Fields: []httpjson.Field{stringField("name", true)}})
	if !ok {
		return
	}
	name := trimOption(req.Name)
	if name == nil {
		problem(w, r, invalid("tag name must not be empty"))
		return
	}
	repo, git, ok := h.repo(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	token, err := h.optionalToken(r, a, repo)
	if err != nil {
		problem(w, r, err)
		return
	}
	lock := h.remoteLock(p["id"])
	lock.Lock()
	_, err = git.PushTag(r.Context(), *name, token)
	lock.Unlock()
	if err != nil {
		problem(w, r, err)
		return
	}
	status, err := git.Status(h.lifecycle)
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, status)
}
