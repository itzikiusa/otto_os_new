package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
)

func (h *Host) swarmInWorkspace(ctx context.Context, user identity.User, workspace, id string) (swarmrepo.Swarm, error) {
	if e := h.roles.Check(ctx, user, workspace, auth.Editor); e != nil {
		return swarmrepo.Swarm{}, e
	}
	row, e := h.options.Repository.GetSwarm(ctx, id)
	if e != nil {
		return row, e
	}
	if row.WorkspaceID != workspace {
		return row, core.Error{Kind: core.NotFound, Detail: "swarm " + id}
	}
	return row, nil
}
func normalizeRecruit(value *swarm.RecruitedAgent, known, providers []string, preferred string) {
	names := map[string]bool{}
	for _, name := range known {
		names[name] = true
	}
	skills := make([]swarm.RecruitedSkill, 0, len(value.Skills))
	for _, skill := range value.Skills {
		if names[skill.Name] {
			skills = append(skills, skill)
		}
	}
	value.Skills = skills
	available := func(name string) bool {
		for _, provider := range providers {
			if provider == name {
				return true
			}
		}
		return false
	}
	if !available(value.SuggestedProvider) {
		value.SuggestedProvider = "claude"
		if available(preferred) {
			value.SuggestedProvider = preferred
		} else if len(providers) > 0 {
			value.SuggestedProvider = providers[0]
		}
	}
}

// Recruit binds the genuine meta/headless runner. It does not create an agent;
// the returned normalized proposal remains a person's later hire decision.
func (h *Host) Recruit(parent context.Context, user identity.User, workspace string, req swarm.RecruitReq) (*swarm.RecruitedAgent, error) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return nil, e
	}
	defer release()
	if e = h.roles.Check(ctx, user, workspace, auth.Editor); e != nil {
		return nil, e
	}
	name, mission := "New swarm", ""
	titles := []string{}
	var nominal string
	if req.SwarmID != nil {
		row, e := h.swarmInWorkspace(ctx, user, workspace, *req.SwarmID)
		if e != nil {
			return nil, e
		}
		name, mission = row.Name, row.Description
		agents, _ := h.options.Repository.ListAgents(ctx, row.ID)
		nominal = "recruiter"
		if len(agents) > 0 {
			nominal = agents[0].ID
		}
		for _, agent := range agents {
			titles = append(titles, agent.Title)
		}
	}
	known := []string{}
	for _, skill := range h.options.Library.ListSkills() {
		known = append(known, skill.Name)
	}
	capped := swarm.CapSkillsForRole(known, req.Role, swarm.RecruiterSkillCap)
	providers := h.AvailableProviders()
	ws, e := h.workspaces.Get(ctx, workspace)
	if e != nil {
		return nil, e
	}
	provider := h.ResolveProviderOrFallback(ctx, &ws, nil, "swarm_meta_provider")
	prompt := swarm.RecruiterPrompt(req.Role, name, mission, titles, capped, providers, req.Context, req.NamingTheme)
	var reply string
	var runID *string
	if req.SwarmID == nil {
		reply, e = h.options.Orchestrator.RunAgent(ctx, prompt, h.options.TempDir, nil, 240*time.Second)
		if e != nil {
			return nil, e
		}
	} else {
		turn, e := h.options.Control.AdmitMeta(*req.SwarmID, "recruit")
		if e != nil {
			return nil, e
		}
		work, done, e := h.admitOperation(h.ctx)
		if e != nil {
			turn.Close()
			return nil, e
		}
		type result struct {
			raw *string
			id  string
			err error
		}
		finished := make(chan result, 1)
		go func() {
			defer done()
			defer turn.Close()
			defer func() {
				if p := recover(); p != nil {
					finished <- result{err: core.Error{Kind: core.Internal, Detail: fmt.Sprintf("recruiter task: %v", p)}}
				}
			}()
			raw, id := h.RunSwarmAgent(work, MetaTurnRequest{Workspace: ws, User: user, SwarmID: *req.SwarmID, AgentID: nominal, Provider: provider, Kind: "recruit", Title: "Recruit: " + req.Role, CWD: h.options.TempDir, Prompt: prompt, TranscriptOK: func(text string) bool { return swarm.ParseRecruited(text) != nil }}, turn.Cancel)
			finished <- result{raw: raw, id: id}
		}()
		select {
		case result := <-finished:
			if result.err != nil {
				return nil, result.err
			}
			if result.raw == nil {
				return nil, core.Error{Kind: core.Upstream, Detail: "recruiter produced nothing (stopped or stuck)"}
			}
			reply = *result.raw
			runID = &result.id
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	value := swarm.ParseRecruited(reply)
	if value == nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "recruiter returned no usable definition"}
	}
	normalizeRecruit(value, known, providers, provider)
	if runID != nil {
		raw, _ := json.Marshal(value)
		_, _ = h.options.Repository.UpdateRunMaterializedResult(ctx, *runID, swarmrepo.RunPatch{Result: nullablePointer(valuePointer(json.RawMessage(raw)))})
		h.EmitRun(ctx, *runID)
	}
	return value, nil
}

// Plan uses the source sequential angle planners and reconciler, keeping their
// accepted work/slot owned when a requesting HTTP client goes away.
func (h *Host) Plan(parent context.Context, user identity.User, workspace, id string) ([]swarmrepo.SwarmTask, error) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return nil, e
	}
	defer release()
	if e = h.roles.Check(ctx, user, workspace, auth.Editor); e != nil {
		return nil, e
	}
	project, e := h.options.Repository.GetProject(ctx, id)
	if e != nil {
		return nil, e
	}
	if project.WorkspaceID != workspace {
		return nil, core.Error{Kind: core.NotFound, Detail: "project " + id}
	}
	goal := ""
	if project.GoalMD != nil {
		goal = *project.GoalMD
	}
	if strings.TrimSpace(goal) == "" {
		return nil, core.Error{Kind: core.Invalid, Detail: "project has no goal to plan"}
	}
	agents, _ := h.options.Repository.ListAgents(ctx, project.SwarmID)
	presets := []swarm.PresetAgent{}
	for _, a := range agents {
		presets = append(presets, swarm.PresetAgent{Key: a.ID, Name: a.Name, Title: a.Title, Provider: a.Provider, Specialization: a.Specialization})
	}
	cwd := h.options.TempDir
	if project.RepoPath != nil {
		cwd = h.expandTilde(*project.RepoPath)
	}
	ws, e := h.workspaces.Get(ctx, workspace)
	if e != nil {
		return nil, e
	}
	provider := h.ResolveProviderOrFallback(ctx, &ws, nil, "swarm_meta_provider")
	nominal := "planner"
	if len(agents) > 0 {
		nominal = agents[0].ID
	}
	turn, e := h.options.Control.AdmitMeta(project.SwarmID, "plan")
	if e != nil {
		return nil, e
	}
	work, done, e := h.admitOperation(h.ctx)
	if e != nil {
		turn.Close()
		return nil, e
	}
	type result struct {
		raw json.RawMessage
		err error
	}
	finished := make(chan result, 1)
	go func() {
		defer done()
		defer turn.Close()
		defer func() {
			if p := recover(); p != nil {
				finished <- result{err: core.Error{Kind: core.Internal, Detail: fmt.Sprintf("planner task: %v", p)}}
			}
		}()
		candidates := []string{}
		angles := swarm.PlannerAngles()
		run := func(title, prompt string) *string {
			raw, _ := h.RunSwarmAgent(work, MetaTurnRequest{Workspace: ws, User: user, SwarmID: project.SwarmID, ProjectID: &project.ID, AgentID: nominal, Provider: provider, Kind: "plan", Title: title, CWD: cwd, Prompt: prompt, TranscriptOK: swarm.PlanOK}, turn.Cancel)
			return raw
		}
		for i, angle := range angles {
			raw := run(fmt.Sprintf("Plan %d/%d: %s", i+1, len(angles), project.Name), swarm.PlannerPrompt(project.Name, goal, presets, angle))
			if raw != nil && swarm.PlanOK(*raw) {
				candidates = append(candidates, *raw)
			}
		}
		var final json.RawMessage
		if len(candidates) > 1 {
			raw := run("Plan summary: "+project.Name, swarm.PlannerSummarizerPrompt(project.Name, goal, presets, candidates))
			if raw != nil {
				final = swarm.ExtractPlan(*raw)
			}
			if final == nil {
				final = swarm.ExtractPlan(candidates[0])
			}
		} else if len(candidates) == 1 {
			final = swarm.ExtractPlan(candidates[0])
		}
		finished <- result{raw: final}
	}()
	var final json.RawMessage
	select {
	case result := <-finished:
		if result.err != nil {
			return nil, result.err
		}
		final = result.raw
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if final == nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "planner produced no tasks (stopped or stuck)"}
	}
	return h.persistPlannerTasks(ctx, project, agents, user.ID, final)
}
func (h *Host) persistPlannerTasks(ctx context.Context, p swarmrepo.SwarmProject, agents []swarmrepo.SwarmAgent, user string, raw json.RawMessage) ([]swarmrepo.SwarmTask, error) {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	var tasks []map[string]json.RawMessage
	_ = json.Unmarshal(fields["tasks"], &tasks)
	get := func(task map[string]json.RawMessage, key, fallback string) string {
		var value string
		if string(task[key]) == "null" || json.Unmarshal(task[key], &value) != nil {
			return fallback
		}
		return value
	}
	created := []swarmrepo.SwarmTask{}
	byTitle := map[string]string{}
	for i, input := range tasks {
		title := strings.TrimSpace(get(input, "title", ""))
		if title == "" {
			continue
		}
		description := get(input, "description", "")
		var assignee *string
		var role string
		if string(input["assignee_title"]) != "null" && json.Unmarshal(input["assignee_title"], &role) == nil {
			for _, agent := range agents {
				if asciiEqualFold(agent.Title, strings.TrimSpace(role)) {
					assignee = valuePointer(agent.ID)
					break
				}
			}
		}
		if assignee == nil {
			assignee = h.bestFitAgent(ctx, p.SwarmID, title+" "+description)
		}
		task, e := h.options.Repository.CreateTask(ctx, swarmrepo.NewTask{ProjectID: p.ID, SwarmID: p.SwarmID, WorkspaceID: p.WorkspaceID, Title: title, Description: description, AssigneeAgentID: assignee, Status: "todo", Priority: get(input, "priority", "medium"), DependsOn: json.RawMessage(`[]`), Labels: json.RawMessage(`[]`), OrderIdx: int64(i), CreatedBy: user})
		if e == nil {
			h.emitTask(ctx, task.ID)
			byTitle[lowerText(title)] = task.ID
			created = append(created, task)
		}
	}
	// Source intentionally zips the unfiltered inputs with successful rows.
	for i, task := range created {
		var values []json.RawMessage
		_ = json.Unmarshal(tasks[i]["depends_on_titles"], &values)
		deps := []string{}
		for _, raw := range values {
			var title string
			if json.Unmarshal(raw, &title) == nil {
				if id, ok := byTitle[lowerText(title)]; ok {
					deps = append(deps, id)
				}
			}
		}
		if len(deps) > 0 {
			raw, _ := json.Marshal(deps)
			_, _ = h.options.Repository.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{DependsOn: valuePointer(json.RawMessage(raw))})
			h.emitTask(ctx, task.ID)
		}
	}
	return h.options.Repository.ListTasks(ctx, p.ID)
}
