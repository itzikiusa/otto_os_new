package githttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/gitservice"
	"otto/internal/httpjson"
	"strconv"
)

func (h *Handler) registerRecovery() {
	for _, entry := range []struct{ method, action string }{{"GET", "reflog"}, {"GET", "rebase/plan"}, {"POST", "rebase/plan"}, {"POST", "rebase/skip"}, {"GET", "bisect"}, {"POST", "bisect"}} {
		action := entry.action
		h.add(entry.method, "/repos/{id}/"+action, func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
			h.recoveryHTTP(w, r, a, p, action)
		})
	}
}
func (h *Handler) recoveryHTTP(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string, action string) {
	var plan gitservice.InteractivePlan
	var bisect gitservice.BisectRequest
	var ok bool
	if r.Method == "POST" {
		switch action {
		case "rebase/plan":
			commitSchema := httpjson.Schema{Name: "PlanCommit", Fields: []httpjson.Field{stringField("sha", true), stringField("subject", true), {Name: "action", Kind: httpjson.Enum, Required: true, Variants: []string{"pick", "squash", "edit"}}}}
			element := httpjson.Field{Kind: httpjson.Struct, Schema: &commitSchema}
			plan, ok = decode[gitservice.InteractivePlan](w, r, httpjson.Schema{Name: "InteractivePlan", Fields: []httpjson.Field{stringField("head_sha", true), stringField("onto_sha", true), stringField("base_sha", true), {Name: "commits", Kind: httpjson.Array, Required: true, Element: &element}}})
			if !ok {
				return
			}
		case "bisect":
			bisect, ok = decode[gitservice.BisectRequest](w, r, httpjson.Schema{Name: "BisectRequest", Fields: []httpjson.Field{{Name: "op", Kind: httpjson.Enum, Required: true, Variants: []string{"start", "good", "bad", "skip", "reset"}}, stringField("good", false), stringField("bad", false), stringField("expected_head", false)}})
			if !ok {
				return
			}
		}
	}
	role := auth.Viewer
	if r.Method == "POST" {
		role = auth.Editor
		lock := h.repoLock(p["id"])
		lock.Lock()
		defer lock.Unlock()
	}
	_, git, ok := h.repo(w, r, a, p["id"], role)
	if !ok {
		return
	}
	var result any
	var err error
	if r.Method == "POST" {
		switch action {
		case "rebase/plan":
			result, err = git.StartInteractiveRebase(r.Context(), plan)
		case "rebase/skip":
			result, err = git.SkipRebase(r.Context())
		case "bisect":
			result, err = git.BisectAction(r.Context(), bisect)
		}
	} else {
		switch action {
		case "bisect":
			result, err = git.BisectState(r.Context())
		case "rebase/plan", "reflog":
			query, queryErr := parseQuery(r)
			if queryErr != nil {
				httpjson.Text(w, 400, queryErr.Error())
				return
			}
			if action == "rebase/plan" {
				if !query.Has("onto") {
					httpjson.Text(w, 400, "Failed to deserialize query string: missing field `onto`")
					return
				}
				result, err = git.InteractivePlan(r.Context(), query.Get("onto"))
			} else {
				var values [2]uint64
				values[0] = 50
				for i, key := range []string{"limit", "skip"} {
					if query.Has(key) {
						values[i], err = strconv.ParseUint(query.Get(key), 10, 64)
						if err != nil {
							httpjson.Text(w, 400, "Failed to deserialize query string: invalid digit found in string")
							return
						}
					}
				}
				result, err = git.RecoveryLog(r.Context(), values[0], values[1])
			}
		}
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, result)
}
