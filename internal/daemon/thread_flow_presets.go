package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/state"
	"otto/internal/threadflows"
	"otto/internal/workspaces"
)

const threadFlowPresetsPath = "/api/v1/thread-flows/presets"

func newThreadFlowPresets(store *state.Store, policy authRoutePolicy, tokens *auth.Repo) http.Handler {
	resolve := memoryHTTPResolve(tokens)
	roles := access.NewRoleChecker(store)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, err := resolve(r)
		if err != nil {
			WriteProblem(w, err)
			return
		}
		read := r.Method == http.MethodGet || r.Method == http.MethodHead
		need, denial := access.View, "requires agents:view"
		if !read {
			if actor.MCPOnly {
				WriteProblem(w, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
				return
			}
			if err := policy.managedWrite(r, actor); err != nil {
				WriteProblem(w, err)
				return
			}
			need, denial = access.Edit, "requires agents:edit"
		}
		if err := policy.grants.CheckGlobal(r.Context(), actor.EffectiveUser, access.Agents, need, denial); err != nil {
			WriteProblem(w, err)
			return
		}
		if actor.IsScoped() {
			WriteProblem(w, forbidden("session share credentials cannot access Thread Flows"))
			return
		}
		if read {
			listThreadFlowPresets(w, r, store, roles, actor)
			return
		}
		mutateThreadFlowPreset(w, r, store, roles, actor)
	})
}

func threadFlowWorkspaceQuery(r *http.Request) (*string, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query["workspace_id"]) > 1 {
		return nil, core.Error{Kind: core.Invalid, Detail: "invalid workspace_id query"}
	}
	if value := query["workspace_id"]; len(value) == 1 {
		return &value[0], nil
	}
	return nil, nil
}

func threadFlowWorkspaceRole(ctx context.Context, roles *access.RoleChecker, actor auth.Context, workspace string, minimum auth.Role) error {
	if workspace == workspaces.ScratchWorkspaceID && !actor.EffectiveUser.IsRoot {
		return forbidden("Thread Flows require a project workspace")
	}
	if actor.MCPScope != nil && actor.MCPScope.WorkspaceID != nil && *actor.MCPScope.WorkspaceID != workspace {
		return forbidden("credential is scoped to another workspace")
	}
	return roles.Check(ctx, actor.EffectiveUser, workspace, minimum)
}

func listThreadFlowPresets(w http.ResponseWriter, r *http.Request, store *state.Store, roles *access.RoleChecker, actor auth.Context) {
	workspace, err := threadFlowWorkspaceQuery(r)
	if err != nil {
		WriteProblem(w, err)
		return
	}
	if workspace == nil && actor.MCPScope != nil {
		workspace = actor.MCPScope.WorkspaceID
	}
	if workspace != nil {
		if err := threadFlowWorkspaceRole(r.Context(), roles, actor, *workspace, auth.Viewer); err != nil {
			WriteProblem(w, err)
			return
		}
	}
	presets, err := threadflows.ListPresets(r.Context(), store.Reader, workspace)
	if err != nil {
		WriteProblem(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodHead {
		_ = json.NewEncoder(w).Encode(struct {
			Presets []threadflows.Preset `json:"presets"`
		}{presets})
	}
}

func mutateThreadFlowPreset(w http.ResponseWriter, r *http.Request, store *state.Store, roles *access.RoleChecker, actor auth.Context) {
	authorize := func(ctx context.Context, workspace *string) error {
		if workspace != nil {
			return threadFlowWorkspaceRole(ctx, roles, actor, *workspace, auth.Editor)
		}
		if !actor.EffectiveUser.IsRoot || actor.ManagedSessionID != nil || actor.MCPInternal ||
			actor.MCPScope != nil && actor.MCPScope.WorkspaceID != nil {
			return forbidden("only the root user can change global presets")
		}
		return nil
	}

	ctx := r.Context()
	id, err := url.PathUnescape(strings.TrimPrefix(r.URL.EscapedPath(), threadFlowPresetsPath+"/"))
	if err != nil {
		WriteProblem(w, core.Error{Kind: core.Invalid, Detail: "invalid preset path"})
		return
	}
	switch r.Method {
	case http.MethodPost:
		fields, ok := httpjson.Decode(w, r, threadflows.CreatePresetSchema)
		if !ok {
			return
		}
		row, err := threadflows.CreatePreset(ctx, store, actor.EffectiveUser.ID, threadflows.DecodePresetChange(fields), authorize)
		if err != nil {
			WriteProblem(w, err)
			return
		}
		writeJSON(w, r, http.StatusCreated, row)
	case http.MethodPut:
		fields, ok := httpjson.Decode(w, r, threadflows.UpdatePresetSchema)
		if !ok {
			return
		}
		row, err := threadflows.UpdatePreset(ctx, store, actor.EffectiveUser.ID, id, threadflows.DecodePresetChange(fields), authorize)
		if err != nil {
			WriteProblem(w, err)
			return
		}
		writeJSON(w, r, http.StatusOK, row)
	case http.MethodDelete:
		workspace, err := threadFlowWorkspaceQuery(r)
		if err != nil {
			WriteProblem(w, err)
			return
		}
		reset, err := threadflows.DeletePreset(ctx, store, id, workspace, authorize)
		if err != nil {
			WriteProblem(w, err)
			return
		}
		writeJSON(w, r, http.StatusOK, struct {
			Deleted bool `json:"deleted"`
			Reset   bool `json:"reset_builtin"`
		}{true, reset})
	}
}
