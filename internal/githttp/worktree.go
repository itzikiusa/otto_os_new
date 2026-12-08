package githttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/gitservice"
	"otto/internal/httpjson"
	"strings"
)

func (h *Handler) registerWorktrees() {
	for _, entry := range []struct{ method, action string }{{"GET", "head/remotes"}, {"GET", "worktrees"}, {"GET", "worktrees/status"}, {"POST", "worktrees/remove"}, {"POST", "worktrees/prune"}, {"GET", "submodules"}, {"POST", "submodules/update"}} {
		action := entry.action
		h.add(entry.method, "/repos/{id}/"+action, func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
			h.worktreeHTTP(w, r, a, p, action)
		})
	}
}
func (h *Handler) worktreeHTTP(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string, action string) {
	type removeRequest struct {
		Path  string `json:"path"`
		Force *bool  `json:"force"`
	}
	type updateRequest struct {
		Path *string `json:"path"`
	}
	var remove removeRequest
	var update updateRequest
	var ok bool
	if action == "worktrees/remove" {
		remove, ok = decode[removeRequest](w, r, httpjson.Schema{Name: "WorktreeRemoveReq", Fields: []httpjson.Field{stringField("path", true), field("force", httpjson.Bool, false, true)}})
		if !ok {
			return
		}
		if strings.TrimSpace(remove.Path) == "" {
			problem(w, r, invalid("worktree path must not be empty"))
			return
		}
	}
	if action == "submodules/update" {
		update, ok = decode[updateRequest](w, r, httpjson.Schema{Name: "SubmoduleUpdateReq", Fields: []httpjson.Field{stringField("path", false)}})
		if !ok {
			return
		}
	}
	role := auth.Viewer
	var unlock func()
	if r.Method == "POST" {
		role = auth.Editor
		lock := h.repoLock(p["id"])
		lock.Lock()
		unlock = lock.Unlock
		defer unlock()
	}
	_, git, ok := h.repo(w, r, a, p["id"], role)
	if !ok {
		return
	}
	var result any
	var err error
	switch action {
	case "head/remotes":
		var remotes []string
		remotes, err = git.HeadRemotes(r.Context())
		result = map[string]any{"remotes": remotes}
	case "worktrees":
		result, err = git.Worktrees(r.Context())
	case "worktrees/status":
		query, parseErr := parseQuery(r)
		if parseErr != nil {
			httpjson.Text(w, 400, parseErr.Error())
			return
		}
		var info gitservice.WorktreeInfo
		var owned bool
		info, owned, err = git.WorktreeInspect(r.Context(), strings.TrimSpace(query.Get("path")))
		if err == nil {
			if !owned && !info.IsMain && !info.Prunable {
				info.Risks = append(info.Risks, "Otto can't verify it belongs to this repo, so it won't remove it")
			}
			result = info
		}
	case "worktrees/prune":
		_, err = git.WorktreePrune(r.Context())
		if err == nil {
			result, err = git.Worktrees(r.Context())
		}
	case "worktrees/remove":
		path := strings.TrimSpace(remove.Path)
		var rows []gitservice.WorktreeInfo
		rows, err = git.Worktrees(r.Context())
		if err != nil {
			break
		}
		var selected *gitservice.WorktreeInfo
		for _, row := range rows {
			if row.Path == path {
				copy := row
				selected = &copy
				break
			}
		}
		if selected == nil {
			err = invalid("'" + path + "' is not a worktree of this repo")
			break
		}
		if selected.IsMain {
			err = invalid("cannot remove the main worktree")
			break
		}
		if selected.Prunable {
			_, err = git.WorktreePrune(r.Context())
		} else {
			force := remove.Force != nil && *remove.Force
			if force && !selected.DirtyKnown {
				err = core.Error{Kind: core.Conflict, Detail: "Worktree status is unknown; retry the status check before forcing removal"}
				break
			}
			err = git.WorktreeRemoveChecked(r.Context(), path, force)
		}
		if err == nil {
			result, err = git.Worktrees(r.Context())
		}
	case "submodules":
		result, err = git.Submodules(r.Context())
	case "submodules/update":
		if update.Path != nil {
			update.Path = trimOption(*update.Path)
		}
		if update.Path != nil {
			var modules []gitservice.SubmoduleInfo
			modules, err = git.Submodules(r.Context())
			if err != nil {
				break
			}
			known := false
			for _, module := range modules {
				if module.Path == *update.Path {
					known = true
				}
			}
			if !known {
				err = invalid("'" + *update.Path + "' is not a submodule of this repo")
				break
			}
		}
		_, err = git.UpdateSubmodules(r.Context(), update.Path)
		if err == nil {
			result, err = git.Submodules(r.Context())
		}
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, result)
}
