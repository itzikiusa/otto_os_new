package githttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"strings"
)

func (h *Handler) registerMerge() {
	for _, entry := range []struct{ method, action string }{{"POST", "merge"}, {"POST", "merge/preview"}, {"GET", "merge/status"}, {"POST", "merge/abort"}, {"POST", "merge/commit"}, {"GET", "conflict"}, {"POST", "conflict/resolve"}} {
		action := entry.action
		h.add(entry.method, "/repos/{id}/"+action, func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
			h.mergeHTTP(w, r, a, p, action)
		})
	}
}
func (h *Handler) mergeHTTP(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string, action string) {
	type mergeRequest struct {
		Source    string `json:"source"`
		Target    string `json:"target"`
		Strategy  string `json:"strategy"`
		AutoStash bool   `json:"auto_stash"`
	}
	type completeRequest struct {
		Message *string `json:"message"`
	}
	type resolveRequest struct {
		Path    string  `json:"path"`
		Content string  `json:"content"`
		Side    *string `json:"side"`
	}
	var merge mergeRequest
	var complete completeRequest
	var resolve resolveRequest
	var ok bool
	switch action {
	case "merge", "merge/preview":
		fields := []httpjson.Field{stringField("source", true), stringField("target", true)}
		if action == "merge" {
			fields = append(fields, httpjson.Field{Name: "strategy", Kind: httpjson.Enum, Default: true, Variants: []string{"merge_commit", "ff", "ff_only", "squash"}}, httpjson.Field{Name: "auto_stash", Kind: httpjson.Bool, Default: true})
		}
		merge, ok = decode[mergeRequest](w, r, httpjson.Schema{Name: "MergeBranchReq", Fields: fields})
		if !ok {
			return
		}
		if merge.Strategy == "" {
			merge.Strategy = "merge_commit"
		}
	case "merge/commit":
		complete, ok = decode[completeRequest](w, r, httpjson.Schema{Name: "MergeCommitReq", Fields: []httpjson.Field{stringField("message", false)}})
		if !ok {
			return
		}
	case "conflict/resolve":
		resolve, ok = decode[resolveRequest](w, r, httpjson.Schema{Name: "ResolveConflictReq", Fields: []httpjson.Field{stringField("path", true), {Name: "content", Kind: httpjson.String, Default: true}, stringField("side", false)}})
		if !ok {
			return
		}
		if strings.TrimSpace(resolve.Path) == "" {
			problem(w, r, invalid("path must not be empty"))
			return
		}
	}
	role := auth.Editor
	if action == "merge/preview" || action == "merge/status" || action == "conflict" {
		role = auth.Viewer
	}
	var unlock func()
	if role == auth.Editor {
		lock := h.repoLock(p["id"])
		lock.Lock()
		unlock = lock.Unlock
		defer func() {
			if unlock != nil {
				unlock()
			}
		}()
	}
	_, git, ok := h.repo(w, r, a, p["id"], role)
	if !ok {
		return
	}
	var result any
	var err error
	switch action {
	case "merge":
		result, err = git.Merge(r.Context(), merge.Source, merge.Target, merge.Strategy, merge.AutoStash)
	case "merge/preview":
		result, err = git.MergePreview(r.Context(), merge.Source, merge.Target)
	case "merge/status":
		result, err = git.MergeStatus(r.Context())
	case "merge/abort":
		result, err = git.AbortMerge(r.Context())
	case "merge/commit":
		result, err = git.CompleteMerge(r.Context(), complete.Message)
	case "conflict":
		query, parseErr := parseQuery(r)
		if parseErr != nil {
			httpjson.Text(w, 400, parseErr.Error())
			return
		}
		if !query.Has("path") {
			httpjson.Text(w, 400, "Failed to deserialize query string: missing field `path`")
			return
		}
		path := query.Get("path")
		if strings.TrimSpace(path) == "" {
			problem(w, r, invalid("path must not be empty"))
			return
		}
		result, err = git.ReadConflict(r.Context(), path)
	case "conflict/resolve":
		if resolve.Side != nil {
			err = git.ResolveSide(r.Context(), resolve.Path, *resolve.Side)
		} else {
			err = git.WriteResolution(r.Context(), resolve.Path, resolve.Content)
		}
		if err == nil {
			unlock()
			unlock = nil
			result, err = git.Status(r.Context())
		}
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, result)
}
