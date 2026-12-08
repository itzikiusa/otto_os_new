package swarm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"otto/internal/core"
	"otto/internal/expr"
	"otto/internal/orderedjson"
	"otto/internal/state"
	"otto/internal/swarm/control"
	"otto/internal/swarmrepo"
)

type ServiceOptions struct {
	Store      *state.Store
	Repository *swarmrepo.Repository
	Control    *control.State
	Home       *string
}

// Service owns no workers or sessions. Runtime owns actual stop/kill/join before
// destructive row operations; both share the same Control operation registries.
type Service struct {
	repo    *swarmrepo.Repository
	control *control.State
	home    *string
}

func NewService(o ServiceOptions) (*Service, error) {
	if !o.Repository.UsesStore(o.Store) || o.Control == nil {
		return nil, fmt.Errorf("swarm service requires selected Store repository and shared control")
	}
	var home *string
	if o.Home != nil {
		v := *o.Home
		home = &v
	}
	return &Service{o.Repository, o.Control, home}, nil
}
func (s *Service) DependenciesMatch(store *state.Store, registry *control.State) bool {
	return s != nil && registry != nil && s.control == registry && s.repo.UsesStore(store)
}
func (s *Service) Repository() *swarmrepo.Repository { return s.repo }
func (s *Service) Control() *control.State           { return s.control }
func optional[T any](v *T, otherwise T) T {
	if v != nil {
		return *v
	}
	return otherwise
}
func some[T any](v *T) **T {
	if v == nil {
		return nil
	}
	return &v
}
func (s *Service) expandTilde(p string) string {
	if s.home == nil {
		return p
	}
	if p == "~" {
		return *s.home
	}
	if strings.HasPrefix(p, "~/") {
		return strings.TrimRight(*s.home, "/") + "/" + p[2:]
	}
	return p
}
func ActivationRefused(reason *string, cost float64, maxCost *float64, runs int64, maxRuns *int64) *string {
	var why string
	switch {
	case reason != nil && *reason != "":
		why = "paused with a reason"
	case maxCost != nil && cost >= *maxCost:
		why = "cost budget reached"
	case maxRuns != nil && runs >= *maxRuns:
		why = "run budget reached"
	default:
		return nil
	}
	return &why
}
func (s *Service) CreateSwarm(ctx context.Context, workspace, user string, r CreateSwarmReq, provider string) (swarmrepo.Swarm, error) {
	config := r.Config
	if config == nil {
		v, _ := json.Marshal(map[string]any{"provider": provider, "max_parallel_sessions": 4, "cwd_mode": "scratch", "auto_submit": false})
		raw := json.RawMessage(v)
		config = &raw
	}
	return s.repo.CreateSwarm(ctx, swarmrepo.NewSwarm{WorkspaceID: workspace, Name: r.Name, Description: optional(r.Description, ""), PresetSlug: r.PresetSlug, Config: *config, MaxTotalRuns: r.MaxTotalRuns, MaxCostUSD: r.MaxCostUSD, MaxRuntimeSecs: r.MaxRuntimeSecs, MaxAttempts: r.MaxAttempts, CreatedBy: user})
}
func (s *Service) UpdateSwarm(ctx context.Context, id string, r UpdateSwarmReq, editor string) (swarmrepo.Swarm, error) {
	status := r.Status
	if status != nil {
		cur, e := s.repo.GetSwarm(ctx, id)
		if e != nil {
			return swarmrepo.Swarm{}, e
		}
		next := *status
		if next == "active" {
			maxCost, maxRuns := cur.MaxCostUSD, cur.MaxTotalRuns
			if r.MaxCostUSD != nil {
				maxCost = *r.MaxCostUSD
			}
			if r.MaxTotalRuns != nil {
				maxRuns = *r.MaxTotalRuns
			}
			spend, e := s.repo.SwarmSpend(ctx, id)
			if e != nil {
				return swarmrepo.Swarm{}, e
			}
			if why := ActivationRefused(cur.PauseReason, spend.CostUSD, maxCost, spend.TotalRuns, maxRuns); why != nil {
				return swarmrepo.Swarm{}, core.Error{Kind: core.Conflict, Detail: "swarm cannot be set active (" + *why + "); resume it after the pause reason or budget is cleared"}
			}
		}
		if (next == "active" || next == "paused" || next == "aborted") && next != cur.Status {
			if e = s.repo.SetSwarmStatus(ctx, id, next); e != nil {
				return swarmrepo.Swarm{}, e
			}
			status = nil
		} else if next == cur.Status {
			status = nil
		}
	}
	var stamp *string
	if r.Description != nil {
		cur, e := s.repo.GetSwarm(ctx, id)
		if e != nil {
			return swarmrepo.Swarm{}, e
		}
		if *r.Description != cur.Description {
			stamp = &editor
		}
	}
	return s.repo.UpdateSwarm(ctx, id, swarmrepo.SwarmPatch{Name: r.Name, Description: r.Description, Status: status, Config: r.Config, MaxTotalRuns: r.MaxTotalRuns, MaxCostUSD: r.MaxCostUSD, MaxRuntimeSecs: r.MaxRuntimeSecs, MaxAttempts: r.MaxAttempts, PromptUpdatedBy: stamp})
}

type SwarmCounts struct {
	Agents      uint64  `json:"agents"`
	Projects    uint64  `json:"projects"`
	Tasks       uint64  `json:"tasks"`
	RunningRuns int64   `json:"running_runs"`
	TotalRuns   int64   `json:"total_runs"`
	CostUSD     float64 `json:"cost_usd"`
}
type SwarmDetail struct {
	swarmrepo.Swarm
	Agents   []swarmrepo.SwarmAgent   `json:"agents"`
	Projects []swarmrepo.SwarmProject `json:"projects"`
	Counts   SwarmCounts              `json:"counts"`
}

func (s *Service) Detail(ctx context.Context, id string) (SwarmDetail, error) {
	var out SwarmDetail
	var e error
	if out.Swarm, e = s.repo.GetSwarm(ctx, id); e != nil {
		return out, e
	}
	if out.Agents, e = s.repo.ListAgents(ctx, id); e != nil {
		return out, e
	}
	if out.Projects, e = s.repo.ListProjects(ctx, id); e != nil {
		return out, e
	}
	tasks, e := s.repo.CountTasks(ctx, id)
	if e != nil {
		return out, e
	}
	running, e := s.repo.RunningCount(ctx, id)
	if e != nil {
		return out, e
	}
	spend, e := s.repo.SwarmSpend(ctx, id)
	if e != nil {
		return out, e
	}
	out.Counts = SwarmCounts{uint64(len(out.Agents)), uint64(len(out.Projects)), uint64(tasks), running, spend.TotalRuns, spend.CostUSD}
	return out, nil
}
func (s *Service) CreateAgent(ctx context.Context, swarm swarmrepo.Swarm, user string, r CreateAgentReq) (swarmrepo.SwarmAgent, error) {
	return s.repo.CreateAgent(ctx, swarmrepo.NewAgent{SwarmID: swarm.ID, WorkspaceID: swarm.WorkspaceID, Name: r.Name, Title: optional(r.Title, ""), ReportsTo: r.ReportsTo, Provider: r.Provider, Model: r.Model, SoulName: r.SoulName, SoulMD: r.SoulMD, Specialization: optional(r.Specialization, ""), ScopeMD: optional(r.ScopeMD, ""), Skills: optional(r.Skills, json.RawMessage(`[]`)), Schedule: r.Schedule, CWDMode: r.CWDMode, Avatar: optional(r.Avatar, ""), OrderIdx: optional(r.OrderIdx, 0), CreatedBy: user})
}
func (s *Service) UpdateAgent(ctx context.Context, id string, r UpdateAgentReq) (swarmrepo.SwarmAgent, error) {
	return s.repo.UpdateAgent(ctx, id, swarmrepo.AgentPatch{Name: r.Name, Title: r.Title, ReportsTo: some(r.ReportsTo), Provider: r.Provider, Model: some(r.Model), SoulName: some(r.SoulName), SoulMD: some(r.SoulMD), Specialization: r.Specialization, ScopeMD: r.ScopeMD, Skills: r.Skills, Schedule: r.Schedule, CWDMode: some(r.CWDMode), Status: r.Status, OrderIdx: r.OrderIdx})
}
func (s *Service) CreateProject(ctx context.Context, swarm swarmrepo.Swarm, user string, r CreateProjectReq) (swarmrepo.SwarmProject, error) {
	path := r.RepoPath
	if path != nil {
		v := s.expandTilde(*path)
		path = &v
	}
	return s.repo.CreateProject(ctx, swarmrepo.NewProject{SwarmID: swarm.ID, WorkspaceID: swarm.WorkspaceID, Name: r.Name, Description: optional(r.Description, ""), RepoPath: path, GoalMD: r.GoalMD, CreatedBy: user})
}
func (s *Service) UpdateProject(ctx context.Context, id string, r UpdateProjectReq, editor string) (swarmrepo.SwarmProject, error) {
	cur, e := s.repo.GetProject(ctx, id)
	if e != nil {
		return cur, e
	}
	var stamp *string
	if r.Name != nil && *r.Name != cur.Name || r.Description != nil && *r.Description != cur.Description || r.GoalMD != nil && (cur.GoalMD == nil || *r.GoalMD != *cur.GoalMD) {
		stamp = &editor
	}
	path := r.RepoPath
	if path != nil && *path != nil {
		v := s.expandTilde(**path)
		p := &v
		path = &p
	}
	return s.repo.UpdateProject(ctx, id, swarmrepo.ProjectPatch{Name: r.Name, Description: r.Description, RepoPath: path, GoalMD: some(r.GoalMD), Skills: r.Skills, Status: r.Status, OrderIdx: r.OrderIdx, PromptUpdatedBy: stamp})
}
func (s *Service) DeleteProject(ctx context.Context, id string) error {
	_, _ = s.repo.StopActiveRunsForProject(ctx, id)
	return s.repo.DeleteProject(ctx, id)
}
func (s *Service) checkAssignee(ctx context.Context, swarm, agent string) error {
	a, e := s.repo.GetAgent(ctx, agent)
	if e == nil && a.SwarmID == swarm {
		return nil
	}
	var domain core.Error
	if e == nil || errors.As(e, &domain) && domain.Kind == core.NotFound {
		return core.Error{Kind: core.Invalid, Detail: "agent " + agent + " is not in this swarm"}
	}
	return e
}
func (s *Service) CreateTask(ctx context.Context, project swarmrepo.SwarmProject, user string, r CreateTaskReq) (swarmrepo.SwarmTask, error) {
	if r.AssigneeAgentID != nil {
		if e := s.checkAssignee(ctx, project.SwarmID, *r.AssigneeAgentID); e != nil {
			return swarmrepo.SwarmTask{}, e
		}
	}
	return s.repo.CreateTask(ctx, swarmrepo.NewTask{ProjectID: project.ID, SwarmID: project.SwarmID, WorkspaceID: project.WorkspaceID, Title: r.Title, Description: optional(r.Description, ""), AssigneeAgentID: r.AssigneeAgentID, Status: optional(r.Status, "todo"), Priority: optional(r.Priority, "medium"), DependsOn: optional(r.DependsOn, json.RawMessage(`[]`)), Labels: optional(r.Labels, json.RawMessage(`[]`)), OrderIdx: optional(r.OrderIdx, 0), CreatedBy: user})
}

// requestValueEqualSelected materializes external request bytes once and observes
// the selected row projection without feeding its f64 serialization back into Serde.
func requestValueEqualSelected(a, b json.RawMessage) bool {
	av, ae := orderedjson.Decode(a)
	bv, be := orderedjson.DecodeMaterialized(b)
	return ae == nil && be == nil && expr.ValueEqual(av, bv)
}
func sourceRunLabels(raw json.RawMessage) []string {
	out := []string{}
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return out
	}
	for _, v := range entries {
		var label string
		if json.Unmarshal(v, &label) == nil && strings.HasPrefix(label, "source-run:") {
			out = append(out, label)
		}
	}
	return out
}
func RefuseAddedSourceRun(current, next json.RawMessage) error {
	have := map[string]struct{}{}
	for _, v := range sourceRunLabels(current) {
		have[v] = struct{}{}
	}
	for _, v := range sourceRunLabels(next) {
		if _, ok := have[v]; !ok {
			return core.Error{Kind: core.Invalid, Detail: "label `" + v + "` is set by the swarm runtime; it can't be added by hand"}
		}
	}
	return nil
}
func (s *Service) UpdateTask(ctx context.Context, id string, r UpdateTaskReq, editor string) (swarmrepo.SwarmTask, error) {
	task, e := s.repo.GetTask(ctx, id)
	if e != nil {
		return task, e
	}
	release, e := s.control.Operation(ctx, task.SwarmID)
	if e != nil {
		return task, e
	}
	defer release()
	task, e = s.repo.GetTask(ctx, id)
	if e != nil {
		return task, e
	}
	if r.Labels != nil {
		if e = RefuseAddedSourceRun(task.Labels, *r.Labels); e != nil {
			return task, e
		}
	}
	var stamp *string
	if r.Title != nil && *r.Title != task.Title || r.Description != nil && *r.Description != task.Description || r.Labels != nil && !requestValueEqualSelected(*r.Labels, task.Labels) {
		stamp = &editor
	}
	invalidates := r.Status != nil && *r.Status != "verifying" || r.AssigneeAgentID != nil && !sameOptional(*r.AssigneeAgentID, task.AssigneeAgentID)
	if r.AssigneeAgentID != nil && *r.AssigneeAgentID != nil {
		fresh, e := s.repo.GetTask(ctx, id)
		if e != nil {
			return task, e
		}
		if e = s.checkAssignee(ctx, fresh.SwarmID, **r.AssigneeAgentID); e != nil {
			return task, e
		}
	}
	updated, e := s.repo.UpdateTask(ctx, id, swarmrepo.TaskPatch{Title: r.Title, Description: r.Description, AssigneeAgentID: r.AssigneeAgentID, Status: r.Status, Priority: r.Priority, DependsOn: r.DependsOn, Labels: r.Labels, OrderIdx: r.OrderIdx, PromptUpdatedBy: stamp})
	if e != nil {
		return updated, e
	}
	if invalidates {
		s.control.InvalidateTask(id)
		if e = s.repo.StopVerificationRuns(ctx, id); e != nil {
			return swarmrepo.SwarmTask{}, e
		}
	}
	return updated, nil
}
func sameOptional[T comparable](a, b *T) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
func (s *Service) DeleteTask(ctx context.Context, id string) error {
	task, e := s.repo.GetTask(ctx, id)
	if e != nil {
		return e
	}
	release, e := s.control.Operation(ctx, task.SwarmID)
	if e != nil {
		return e
	}
	defer release()
	s.control.InvalidateTask(id)
	if e = s.repo.StopVerificationRuns(ctx, id); e != nil {
		return e
	}
	return s.repo.DeleteTask(ctx, id)
}
func (s *Service) PostHumanMessage(ctx context.Context, swarm swarmrepo.Swarm, user string, r PostMessageReq) (swarmrepo.SwarmMessage, error) {
	return s.repo.CreateMessage(ctx, swarmrepo.NewMessage{SwarmID: swarm.ID, WorkspaceID: swarm.WorkspaceID, ProjectID: r.ProjectID, TaskID: r.TaskID, AuthorUserID: &user, ToAgentID: r.ToAgentID, Kind: optional(r.Kind, "message"), Body: r.Body, Meta: json.RawMessage(`{}`)})
}
func (s *Service) ListBoard(ctx context.Context, swarm string, project, task *string) ([]swarmrepo.SwarmMessage, error) {
	return s.repo.ListBoard(ctx, swarm, project, task, 300)
}

type GraphNode struct {
	ID        string  `json:"id"`
	Kind      string  `json:"kind"`
	Label     string  `json:"label"`
	Status    string  `json:"status"`
	AgentID   *string `json:"agent_id"`
	SessionID *string `json:"session_id"`
	ProjectID *string `json:"project_id"`
}
type GraphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
}
type SwarmGraph struct {
	Nodes []GraphNode `json:"nodes"`
	Edges []GraphEdge `json:"edges"`
}

func (s *Service) Graph(ctx context.Context, swarm string) (SwarmGraph, error) {
	out := SwarmGraph{Nodes: []GraphNode{}, Edges: []GraphEdge{}}
	tasks, e := s.repo.ListTasksForSwarm(ctx, swarm)
	if e != nil {
		return out, e
	}
	for _, t := range tasks {
		project := t.ProjectID
		out.Nodes = append(out.Nodes, GraphNode{ID: "task:" + t.ID, Kind: "task", Label: t.Title, Status: t.Status, AgentID: t.AssigneeAgentID, ProjectID: &project})
		var deps []json.RawMessage
		_ = json.Unmarshal(t.DependsOn, &deps)
		for _, v := range deps {
			var dep string
			if json.Unmarshal(v, &dep) == nil {
				out.Edges = append(out.Edges, GraphEdge{"task:" + dep, "task:" + t.ID, "depends"})
			}
		}
		if t.ParentTaskID != nil {
			out.Edges = append(out.Edges, GraphEdge{"task:" + *t.ParentTaskID, "task:" + t.ID, "handoff"})
		}
	}
	sessions, e := s.repo.LatestTaskSessions(ctx, swarm)
	if e != nil {
		return out, e
	}
	for i := range out.Nodes {
		if id, ok := sessions[strings.TrimPrefix(out.Nodes[i].ID, "task:")]; ok {
			v := id
			out.Nodes[i].SessionID = &v
		}
	}
	return out, nil
}

func (s *Service) ListSwarms(ctx context.Context, workspace string) ([]swarmrepo.Swarm, error) {
	return s.repo.ListSwarms(ctx, workspace)
}

func (s *Service) GetSwarm(ctx context.Context, id string) (swarmrepo.Swarm, error) {
	return s.repo.GetSwarm(ctx, id)
}

func (s *Service) ListAgents(ctx context.Context, swarm string) ([]swarmrepo.SwarmAgent, error) {
	return s.repo.ListAgents(ctx, swarm)
}

func (s *Service) GetAgent(ctx context.Context, id string) (swarmrepo.SwarmAgent, error) {
	return s.repo.GetAgent(ctx, id)
}

func (s *Service) ListProjects(ctx context.Context, swarm string) ([]swarmrepo.SwarmProject, error) {
	return s.repo.ListProjects(ctx, swarm)
}

func (s *Service) GetProject(ctx context.Context, id string) (swarmrepo.SwarmProject, error) {
	return s.repo.GetProject(ctx, id)
}

func (s *Service) ListTasks(ctx context.Context, project string) ([]swarmrepo.SwarmTask, error) {
	return s.repo.ListTasks(ctx, project)
}

func (s *Service) ListTasksForSwarm(ctx context.Context, swarm string) ([]swarmrepo.SwarmTask, error) {
	return s.repo.ListTasksForSwarm(ctx, swarm)
}

func (s *Service) GetTask(ctx context.Context, id string) (swarmrepo.SwarmTask, error) {
	return s.repo.GetTask(ctx, id)
}

func (s *Service) GetRun(ctx context.Context, id string) (swarmrepo.SwarmRun, error) {
	return s.repo.GetRun(ctx, id)
}
func (s *Service) DeleteSwarm(ctx context.Context, id string) error {
	return s.repo.DeleteSwarm(ctx, id)
}
func (s *Service) DeleteAgent(ctx context.Context, id string) error {
	return s.repo.DeleteAgent(ctx, id)
}
func (s *Service) ListRuns(ctx context.Context, f swarmrepo.RunFilter) ([]swarmrepo.SwarmRun, error) {
	return s.repo.ListRuns(ctx, f)
}
func (s *Service) ListRunsLite(ctx context.Context, f swarmrepo.RunFilter) ([]swarmrepo.SwarmRun, error) {
	return s.repo.ListRunsLite(ctx, f)
}
