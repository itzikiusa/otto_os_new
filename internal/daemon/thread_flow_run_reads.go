package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/state"
	"otto/internal/threadflows"
)

const threadFlowHistoryPath = "/api/v1/workspaces/:id/thread-flows"
const threadFlowRunPath = "/api/v1/thread-flows/:run_id"

func newThreadFlowRunReads(store *state.Store, grants *access.GrantsRepo, tokens *auth.Repo) http.Handler {
	resolve := memoryHTTPResolve(tokens)
	roles := access.NewRoleChecker(store)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, err := resolve(r)
		if err != nil {
			WriteProblem(w, err)
			return
		}
		if err := grants.CheckGlobal(r.Context(), actor.EffectiveUser, access.Agents, access.View, "requires agents:view"); err != nil {
			WriteProblem(w, err)
			return
		}
		if actor.IsScoped() {
			WriteProblem(w, forbidden("session share credentials cannot access Thread Flows"))
			return
		}
		authorize := func(ctx context.Context, workspace string) error {
			return threadFlowWorkspaceRole(ctx, roles, actor, workspace, auth.Viewer)
		}
		path := r.URL.EscapedPath()
		if rawWorkspace, ok := strings.CutPrefix(path, "/api/v1/workspaces/"); ok {
			workspace, err := url.PathUnescape(strings.TrimSuffix(rawWorkspace, "/thread-flows"))
			if err != nil {
				WriteProblem(w, core.Error{Kind: core.Invalid, Detail: "invalid Workspace path"})
				return
			}
			listThreadFlowRuns(w, r, store, workspace, authorize)
			return
		}
		id, err := url.PathUnescape(strings.TrimPrefix(path, "/api/v1/thread-flows/"))
		if err != nil {
			WriteProblem(w, core.Error{Kind: core.Invalid, Detail: "invalid Thread Flow path"})
			return
		}
		expected, err := threadFlowWorkspaceQuery(r)
		if err != nil {
			httpjson.Text(w, http.StatusBadRequest, "Failed to deserialize query string: invalid workspace_id")
			return
		}
		snapshot, err := threadflows.ReadRunSnapshot(r.Context(), store.Reader, id, func(ctx context.Context, stored string) error {
			if err := authorize(ctx, stored); err != nil {
				return err
			}
			if expected != nil && *expected != stored {
				return forbidden("run belongs to a different workspace")
			}
			return nil
		})
		if err != nil {
			WriteProblem(w, err)
			return
		}
		writeJSON(w, r, http.StatusOK, snapshot)
	})
}

func listThreadFlowRuns(w http.ResponseWriter, r *http.Request, store *state.Store, workspace string, authorize func(context.Context, string) error) {
	filter, ok := threadFlowHistoryFilter(w, r.URL.RawQuery)
	if !ok {
		return
	}
	if err := authorize(r.Context(), workspace); err != nil {
		WriteProblem(w, err)
		return
	}
	runs, err := threadflows.ListRuns(r.Context(), store.Reader, workspace, filter)
	if err != nil {
		WriteProblem(w, err)
		return
	}
	writeJSON(w, r, http.StatusOK, struct {
		Runs []map[string]json.RawMessage `json:"runs"`
	}{runs})
}

func threadFlowHistoryFilter(w http.ResponseWriter, raw string) (threadflows.RunHistoryFilter, bool) {
	var out threadflows.RunHistoryFilter
	query, err := url.ParseQuery(raw)
	if err != nil {
		httpjson.Text(w, http.StatusBadRequest, "Failed to deserialize query string")
		return out, false
	}
	for _, key := range []string{"session_id", "status", "limit"} {
		if len(query[key]) > 1 {
			httpjson.Text(w, http.StatusBadRequest, "Failed to deserialize query string: duplicate field `"+key+"`")
			return out, false
		}
	}
	if id := query["session_id"]; len(id) == 1 {
		out.SessionID = &id[0]
	}
	if status := query["status"]; len(status) == 1 {
		if !threadflows.IsRunStatus(status[0]) {
			httpjson.Text(w, http.StatusBadRequest, "Failed to deserialize query string: invalid Thread Flow status")
			return out, false
		}
		out.Status = &status[0]
	}
	if limit := query["limit"]; len(limit) == 1 {
		value, err := strconv.ParseUint(strings.TrimPrefix(limit[0], "+"), 10, 32)
		if err != nil {
			httpjson.Text(w, http.StatusBadRequest, "Failed to deserialize query string: invalid limit")
			return out, false
		}
		n := uint32(value)
		out.Limit = &n
	}
	return out, true
}
