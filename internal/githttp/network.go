package githttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/gitservice"
	"otto/internal/httpjson"
	"time"
)

func (h *Handler) registerNetwork() {
	for _, entry := range []struct{ method, action string }{{"POST", "push"}, {"POST", "push/preflight"}, {"GET", "push-target"}, {"POST", "pull"}, {"POST", "fetch"}} {
		action := entry.action
		h.add(entry.method, "/repos/{id}/"+action, func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
			h.networkHTTP(w, r, a, p, action)
		})
	}
	h.add("POST", "/repos/{id}/branch/update-to-upstream", h.branchUpdateToUpstreamHTTP)
}
func optionalBody[T any](w http.ResponseWriter, r *http.Request, schema httpjson.Schema) (T, bool) {
	var value T
	fields, ok := httpjson.OptionalDecode(w, r, schema)
	if !ok {
		return value, false
	}
	if fields == nil {
		return value, true
	}
	return decodeGitFields[T](w, fields, schema)
}
func (h *Handler) networkHTTP(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string, action string) {
	type pushRequest struct {
		Branch   *string                `json:"branch"`
		Force    bool                   `json:"force_with_lease"`
		Expected *gitservice.PushTarget `json:"expected_target"`
	}
	type pullRequest struct {
		AutoStash bool    `json:"auto_stash"`
		Mode      *string `json:"mode"`
	}
	var push pushRequest
	var preflight gitservice.PushPreflightReq
	var pull pullRequest
	var ok bool
	switch action {
	case "push":
		targetSchema := httpjson.Schema{Name: "PushTarget", Fields: []httpjson.Field{stringField("branch", true), stringField("source_sha", true), stringField("remote", true), stringField("destination_ref", true), stringField("destination_hash", true), stringField("remote_sha", false)}}
		push, ok = optionalBody[pushRequest](w, r, httpjson.Schema{Name: "PushReq", Fields: []httpjson.Field{stringField("branch", false), boolField("force_with_lease"), {Name: "expected_target", Kind: httpjson.Struct, Nullable: true, Schema: &targetSchema}}})
		if !ok {
			return
		}
	case "push/preflight":
		preflight, ok = optionalBody[gitservice.PushPreflightReq](w, r, httpjson.Schema{Name: "PushPreflightReq", Fields: []httpjson.Field{stringField("remote", false), stringField("branch", false), boolField("force")}})
		if !ok {
			return
		}
	case "pull":
		pull, ok = optionalBody[pullRequest](w, r, httpjson.Schema{Name: "PullReq", Fields: []httpjson.Field{{Name: "auto_stash", Kind: httpjson.Bool, Default: true}, {Name: "mode", Kind: httpjson.Enum, Nullable: true, Default: true, Variants: []string{"merge", "rebase", "ff_only"}}}})
		if !ok {
			return
		}
	}
	var repoUnlock, remoteUnlock func()
	defer func() {
		if remoteUnlock != nil {
			remoteUnlock()
		}
		if repoUnlock != nil {
			repoUnlock()
		}
	}()
	if action == "pull" {
		lock := h.repoLock(p["id"])
		lock.Lock()
		repoUnlock = lock.Unlock
	}
	arrived := time.Now()
	if action == "push" || action == "pull" {
		lock := h.remoteLock(p["id"])
		lock.Lock()
		remoteUnlock = lock.Unlock
	}
	repo, git, ok := h.repo(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	var result any
	var err error
	if action == "push-target" {
		result, err = git.PushTarget(r.Context())
	} else if action == "push/preflight" {
		result, err = git.PushPreflight(r.Context(), preflight)
	} else {
		var token *gitservice.TransportCredential
		token, err = h.optionalToken(r, a, repo)
		if err == nil {
			switch action {
			case "push":
				var branch *string
				if push.Branch != nil {
					branch = trimOption(*push.Branch)
				}
				if push.Force {
					if push.Expected == nil {
						err = core.Error{Kind: core.Conflict, Detail: "force push requires a captured target — refresh and confirm again"}
					} else if branch != nil && *branch != push.Expected.Branch {
						err = core.Error{Kind: core.Conflict, Detail: "force push branch differs from the confirmed target"}
					} else {
						err = git.PushConfirmed(r.Context(), *push.Expected, token)
					}
				} else {
					_, err = git.PushWith(r.Context(), branch, false, token)
				}
			case "pull":
				mode := git.PullModeDefault(r.Context())
				if pull.Mode != nil {
					mode = *pull.Mode
				}
				var note *string
				if pull.AutoStash {
					_, note, err = git.PullAutostashMode(r.Context(), mode, token)
				} else {
					_, err = git.PullOutcomeMode(r.Context(), mode, token)
				}
				if err == nil {
					remoteUnlock()
					remoteUnlock = nil
					repoUnlock()
					repoUnlock = nil
					status, e := git.Status(h.lifecycle)
					err = e
					result = map[string]any{"status": status, "note": note}
				}
			case "fetch":
				h.touchWatcher(repo, git)
				git.SeedCommitGraph()
				lock := h.remoteLock(p["id"])
				lock.Lock()
				remoteUnlock = lock.Unlock
				h.mu.Lock()
				shared := h.fetchDone[p["id"]].After(arrived)
				h.mu.Unlock()
				if !shared {
					_, err = git.Fetch(r.Context(), token)
					if err == nil {
						h.mu.Lock()
						h.fetchDone[p["id"]] = time.Now()
						h.mu.Unlock()
					}
				}
			}
			if err == nil && result == nil {
				if remoteUnlock != nil {
					remoteUnlock()
					remoteUnlock = nil
				}
				result, err = git.Status(h.lifecycle)
			}
		}
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, result)
}
