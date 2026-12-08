package swarmhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"otto/internal/workspaces"
)

func (h *Handler) check(ctx context.Context, u identity.User, ws string, role auth.Role) error {
	return h.roles.Check(ctx, u, ws, role)
}
func (h *Handler) identityEditor(ctx context.Context, u identity.User, s swarmrepo.Swarm, changed []string) error {
	if len(changed) == 0 || u.IsRoot || s.CreatedBy == u.ID || h.check(ctx, u, s.WorkspaceID, auth.Admin) == nil {
		return nil
	}
	return core.Error{Kind: core.Forbidden, Detail: "only the swarm's creator or a workspace admin can change an agent's " + strings.Join(changed, ", ")}
}
func (h *Handler) emitTask(t swarmrepo.SwarmTask) {
	raw, _ := json.Marshal(t)
	_, _ = h.bindings.Events.Publish(events.SwarmTaskUpdated{WorkspaceID: t.WorkspaceID, SwarmID: t.SwarmID, ProjectID: t.ProjectID, Task: raw})
}
func (h *Handler) dispatch(w http.ResponseWriter, r *http.Request, a auth.Context, op string, p map[string]string) (any, int, error) {
	ctx, u := r.Context(), a.EffectiveUser
	s, repo := h.bindings.Service, h.bindings.Repository
	role := auth.Editor
	if r.Method == "GET" || r.Method == "HEAD" {
		role = auth.Viewer
	}
	done := func(v any, e error) (any, int, error) { return v, 200, e }
	fail := func(e error) (any, int, error) { return nil, 0, e }
	switch op {
	case "presets":
		return done(swarm.ListPresets(), nil)
	case "swarms":
		if e := h.check(ctx, u, p["id"], role); e != nil {
			return fail(e)
		}
		v, e := s.ListSwarms(ctx, p["id"])
		return done(v, e)
	case "create-swarm":
		req, e := decode[swarm.CreateSwarmReq](w, r, swarm.CreateSwarmReqSchema)
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, p["id"], role); e != nil {
			return fail(e)
		}
		available := h.options.Runtime.AvailableProviders()
		first := ""
		if len(available) > 0 {
			first = available[0]
		}
		wsDefault := ""
		if ws, e := workspaces.New(h.bindings.Store).Get(ctx, p["id"]); e == nil {
			wsDefault = meta.WorkspaceDefault(ws.Settings)
		}
		provider := meta.ResolveProvider([]string{wsDefault, first})
		row, e := s.CreateSwarm(ctx, p["id"], u.ID, req, provider)
		if e != nil {
			return fail(e)
		}
		if req.PresetSlug != nil {
			_ = swarm.InstantiatePreset(ctx, repo, row, u.ID, *req.PresetSlug, available, provider)
		}
		v, e := s.Detail(ctx, row.ID)
		return done(v, e)
	case "update-swarm":
		req, e := decode[swarm.UpdateSwarmReq](w, r, swarm.UpdateSwarmReqSchema)
		if e != nil {
			return fail(e)
		}
		row, e := s.GetSwarm(ctx, p["sid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		v, e := s.UpdateSwarm(ctx, row.ID, req, u.ID)
		return done(v, e)
	case "create-agent":
		req, e := decode[swarm.CreateAgentReq](w, r, swarm.CreateAgentReqSchema)
		if e != nil {
			return fail(e)
		}
		row, e := s.GetSwarm(ctx, p["sid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		if e = h.identityEditor(ctx, u, row, hireIdentityFields(row, req)); e != nil {
			return fail(e)
		}
		v, e := s.CreateAgent(ctx, row, u.ID, req)
		return done(v, e)
	case "update-agent":
		req, e := decode[swarm.UpdateAgentReq](w, r, swarm.UpdateAgentReqSchema)
		if e != nil {
			return fail(e)
		}
		row, e := s.GetAgent(ctx, p["aid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		parent, e := s.GetSwarm(ctx, row.SwarmID)
		if e != nil {
			return fail(e)
		}
		if e = h.identityEditor(ctx, u, parent, identityChanges(row, req)); e != nil {
			return fail(e)
		}
		v, e := s.UpdateAgent(ctx, row.ID, req)
		return done(v, e)
	case "delete-agent":
		row, e := s.GetAgent(ctx, p["aid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		return nil, 204, s.DeleteAgent(ctx, row.ID)
	case "create-project":
		req, e := decode[swarm.CreateProjectReq](w, r, swarm.CreateProjectReqSchema)
		if e != nil {
			return fail(e)
		}
		row, e := s.GetSwarm(ctx, p["sid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		v, e := s.CreateProject(ctx, row, u.ID, req)
		return done(v, e)
	case "update-project":
		req, e := decode[swarm.UpdateProjectReq](w, r, swarm.UpdateProjectReqSchema)
		if e != nil {
			return fail(e)
		}
		row, e := s.GetProject(ctx, p["pid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		v, e := s.UpdateProject(ctx, row.ID, req, u.ID)
		return done(v, e)
	case "create-task":
		req, e := decode[swarm.CreateTaskReq](w, r, swarm.CreateTaskReqSchema)
		if e != nil {
			return fail(e)
		}
		row, e := s.GetProject(ctx, p["pid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		v, e := s.CreateTask(ctx, row, u.ID, req)
		if e == nil {
			h.emitTask(v)
		}
		return done(v, e)
	case "update-task":
		req, e := decode[swarm.UpdateTaskReq](w, r, swarm.UpdateTaskReqSchema)
		if e != nil {
			return fail(e)
		}
		row, e := s.GetTask(ctx, p["tid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		v, e := s.UpdateTask(ctx, row.ID, req, u.ID)
		if e == nil {
			h.emitTask(v)
		}
		return done(v, e)
	case "delete-task":
		row, e := s.GetTask(ctx, p["tid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		return nil, 204, s.DeleteTask(ctx, row.ID)
	case "task-story":
		row, e := s.GetTask(ctx, p["tid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		var story any
		var acceptance *string
		if strings.TrimSpace(row.Description) != "" {
			acceptance = &row.Description
		}
		if project, e := s.GetProject(ctx, row.ProjectID); e == nil && project.StoryID != nil {
			if selected, e := h.bindings.Products.GetStory(ctx, *project.StoryID); e == nil {
				story = selected
			}
		}
		return done(map[string]any{"story": story, "acceptance": acceptance}, nil)
	case "run":
		row, e := s.GetRun(ctx, p["rid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		return done(row, nil)
	case "runs":
		q, e := parseQuery(r, "swarm_id", "project_id", "agent_id", "status", "lite")
		if e != nil {
			return failQuery(w, e)
		}
		lite, e := queryBool(q, "lite", false)
		if e != nil {
			return failQuery(w, e)
		}
		if e = h.check(ctx, u, p["id"], role); e != nil {
			return fail(e)
		}
		ws := p["id"]
		f := swarmrepo.RunFilter{WorkspaceID: &ws, SwarmID: q["swarm_id"], ProjectID: q["project_id"], AgentID: q["agent_id"], Status: q["status"]}
		if lite {
			v, e := s.ListRunsLite(ctx, f)
			return done(v, e)
		}
		v, e := s.ListRuns(ctx, f)
		return done(v, e)
	case "tasks":
		row, e := s.GetProject(ctx, p["pid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		v, e := s.ListTasks(ctx, row.ID)
		return done(v, e)
	case "board":
		q, e := parseQuery(r, "project_id", "task_id")
		if e != nil {
			return failQuery(w, e)
		}
		row, e := s.GetSwarm(ctx, p["sid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		v, e := s.ListBoard(ctx, row.ID, q["project_id"], q["task_id"])
		return done(v, e)
	case "post-board":
		req, e := decode[swarm.PostMessageReq](w, r, swarm.PostMessageReqSchema)
		if e != nil {
			return fail(e)
		}
		row, e := s.GetSwarm(ctx, p["sid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		v, e := s.PostHumanMessage(ctx, row, u.ID, req)
		if e == nil {
			raw, _ := json.Marshal(v)
			_, _ = h.bindings.Events.Publish(events.SwarmMessagePosted{WorkspaceID: row.WorkspaceID, SwarmID: row.ID, Message: raw})
		}
		return done(v, e)
	case "swarm", "agents", "projects", "swarm-tasks", "graph":
		row, e := s.GetSwarm(ctx, p["sid"])
		if e != nil {
			return fail(e)
		}
		if e = h.check(ctx, u, row.WorkspaceID, role); e != nil {
			return fail(e)
		}
		switch op {
		case "swarm":
			v, e := s.Detail(ctx, row.ID)
			return done(v, e)
		case "agents":
			v, e := s.ListAgents(ctx, row.ID)
			return done(v, e)
		case "projects":
			v, e := s.ListProjects(ctx, row.ID)
			return done(v, e)
		case "swarm-tasks":
			v, e := s.ListTasksForSwarm(ctx, row.ID)
			return done(v, e)
		case "graph":
			v, e := s.Graph(ctx, row.ID)
			return done(v, e)
		}
	}
	return h.dispatchRuntime(w, r, a, op, p)
}
