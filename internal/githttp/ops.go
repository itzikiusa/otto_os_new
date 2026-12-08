package githttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
)

func (h *Handler) registerOps() {
	for _, entry := range []struct{ method, action string }{{"POST", "rebase"}, {"GET", "rebase-preview"}, {"GET", "pull-mode"}, {"GET", "remotes"}, {"POST", "remotes"}, {"GET", "commit-config"}} {
		action := entry.action
		h.add(entry.method, "/repos/{id}/"+action, func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
			h.opsHTTP(w, r, a, p, action)
		})
	}
}
func (h *Handler) opsHTTP(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string, action string) {
	var rebase struct {
		Onto      string `json:"onto"`
		AutoStash bool   `json:"auto_stash"`
	}
	var remote struct {
		Op   string  `json:"op"`
		Name string  `json:"name"`
		URL  *string `json:"url"`
	}
	var ok bool
	if r.Method == "POST" {
		switch action {
		case "rebase":
			rebase, ok = decode[struct {
				Onto      string `json:"onto"`
				AutoStash bool   `json:"auto_stash"`
			}](w, r, httpjson.Schema{Name: "RebaseReq", Fields: []httpjson.Field{stringField("onto", true), boolField("auto_stash")}})
		case "remotes":
			remote, ok = decode[struct {
				Op   string  `json:"op"`
				Name string  `json:"name"`
				URL  *string `json:"url"`
			}](w, r, httpjson.Schema{Name: "RemoteOpReq", Fields: []httpjson.Field{{Name: "op", Kind: httpjson.Enum, Required: true, Variants: []string{"add", "set_url", "remove"}}, stringField("name", true), {Name: "url", Kind: httpjson.String, Nullable: true, Default: true}}})
		}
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
		defer func() {
			if unlock != nil {
				unlock()
			}
		}()
	}
	if action == "remotes" && r.Method == "POST" {
		remoteLock := h.remoteLock(p["id"])
		remoteLock.Lock()
		defer remoteLock.Unlock()
	}
	repo, git, ok := h.repo(w, r, a, p["id"], role)
	if !ok {
		return
	}
	var result any
	var err error
	switch action {
	case "pull-mode":
		result = map[string]string{"mode": git.PullModeDefault(r.Context())}
	case "commit-config":
		result = git.CommitConfig(r.Context())
	case "remotes":
		if r.Method == "GET" {
			result, err = git.Remotes(r.Context())
		} else {
			result, err = git.RemoteOp(r.Context(), remote.Op, remote.Name, remote.URL)
			if err == nil && remote.Name == "origin" {
				_, err = h.refreshRemote(h.lifecycle, repo)
			}
		}
	case "rebase":
		err = git.Rebase(r.Context(), rebase.Onto, rebase.AutoStash)
		if err == nil {
			unlock()
			unlock = nil
			result, err = git.Status(h.lifecycle)
		}
	case "rebase-preview":
		query, e := parseQuery(r)
		if e != nil {
			httpjson.Text(w, 400, e.Error())
			return
		}
		if !query.Has("onto") {
			httpjson.Text(w, 400, "Failed to deserialize query string: missing field `onto`")
			return
		}
		result, err = git.RebasePreview(r.Context(), query.Get("onto"))
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, result)
}
