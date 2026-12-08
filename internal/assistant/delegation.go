package assistant

import (
	"context"
	"errors"
	"fmt"

	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/assistantrepo"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/personalagents"
	"otto/internal/personalagentsrepo"
	"otto/internal/state"
)

type AgentResolver struct {
	repo      *personalagentsrepo.Repo
	assistant *assistantrepo.Repo
	grants    *access.GrantsRepo
	roles     *access.RoleChecker
}

func NewAgentResolver(store *state.Store) (*AgentResolver, error) {
	if store == nil {
		return nil, errors.New("assistant delegation: actual store required")
	}
	return &AgentResolver{personalagentsrepo.New(store), assistantrepo.New(store), access.NewGrantsRepo(store), access.NewRoleChecker(store)}, nil
}
func (r *AgentResolver) Resolve(ctx context.Context, user identity.User, name string) (personalagentsrepo.PersonalAgent, error) {
	candidates := []personalagentsrepo.PersonalAgent{}
	if agent, e := r.repo.Get(ctx, name); e == nil {
		candidates = append(candidates, agent)
	} else {
		matches, e := r.assistant.PersonalAgentsNamed(ctx, name)
		if e != nil {
			return personalagentsrepo.PersonalAgent{}, e
		}
		for _, match := range matches {
			if agent, e := r.repo.Get(ctx, match.AgentID); e == nil {
				candidates = append(candidates, agent)
			}
		}
	}
	capability, e := r.grants.CapabilityOf(ctx, user, access.ScheduledTasks)
	if e != nil {
		return personalagentsrepo.PersonalAgent{}, e
	}
	if capability < access.Edit {
		return personalagentsrepo.PersonalAgent{}, core.Error{Kind: core.Forbidden, Detail: "delegating needs scheduled_tasks:edit"}
	}
	visible := 0
	allowed := []personalagentsrepo.PersonalAgent{}
	for _, agent := range candidates {
		if r.roles.Check(ctx, user, agent.WorkspaceID, auth.Editor) != nil {
			continue
		}
		visible++
		directs := personalagents.OwnershipOf(agent, user.ID) != personalagents.Other || r.roles.Check(ctx, user, agent.WorkspaceID, auth.Admin) == nil
		if directs {
			allowed = append(allowed, agent)
		}
	}
	return pickDirectable(name, user.ID, visible, allowed)
}
func pickDirectable(name, userID string, visible int, allowed []personalagentsrepo.PersonalAgent) (personalagentsrepo.PersonalAgent, error) {
	if len(allowed) > 1 {
		index := -1
		count := 0
		for i, agent := range allowed {
			if personalagents.OwnershipOf(agent, userID) == personalagents.Owner {
				index = i
				count++
			}
		}
		if count == 1 {
			return allowed[index], nil
		}
	}
	switch len(allowed) {
	case 0:
		if visible > 0 {
			return personalagentsrepo.PersonalAgent{}, core.Error{Kind: core.Forbidden, Detail: "This agent runs as its owner; only the owner or a workspace admin can give it a directive."}
		}
		return personalagentsrepo.PersonalAgent{}, core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("personal agent '%s'", name)}
	case 1:
		return allowed[0], nil
	default:
		return personalagentsrepo.PersonalAgent{}, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("more than one personal agent is named '%s' — pass its id", name)}
	}
}

type Delegations struct {
	tasks    *Tasks
	engine   *personalagents.Engine
	resolver *AgentResolver
}

func NewDelegations(tasks *Tasks, engine *personalagents.Engine, policy *agentpolicy.Service) (*Delegations, error) {
	if tasks == nil || engine == nil || !engine.DependenciesMatch(tasks.threads.o.Store, tasks.threads.o.Manager, policy, tasks.threads.o.Events) {
		return nil, errors.New("assistant delegation: same actual host engine, policy, manager, store and events required")
	}
	resolver, e := NewAgentResolver(tasks.threads.o.Store)
	if e != nil {
		return nil, e
	}
	return &Delegations{tasks, engine, resolver}, nil
}
func (d *Delegations) Delegate(ctx context.Context, user identity.User, thread *string, agentName, directive string) (assistantrepo.Task, error) {
	if e := checkText("directive", directive, 16*1024); e != nil {
		return assistantrepo.Task{}, e
	}
	s := d.tasks
	if thread != nil {
		if _, e := s.threads.repo.GetThread(ctx, user.ID, *thread); e != nil {
			return assistantrepo.Task{}, e
		}
	}
	agent, e := d.resolver.Resolve(ctx, user, agentName)
	if e != nil {
		return assistantrepo.Task{}, e
	}
	run, e := d.engine.SpawnDirective(ctx, agent, directive)
	if e != nil {
		return assistantrepo.Task{}, e
	}
	task, e := s.threads.repo.CreateTask(ctx, assistantrepo.NewTask{OwnerUserID: user.ID, ThreadID: cloneString(thread), Kind: "delegation", State: "running", Title: "Asked " + agent.Name, Detail: takeChars(directive, 4000), Origin: "thread", AgentID: &agent.ID})
	if e != nil {
		return assistantrepo.Task{}, e
	}
	if e = s.threads.repo.SetTaskAgentRun(ctx, task.ID, agent.ID, run.ID); e != nil {
		return assistantrepo.Task{}, e
	}
	task, e = s.threads.repo.GetTaskAny(ctx, task.ID)
	if e != nil {
		return assistantrepo.Task{}, e
	}
	s.emitTaskOnly(task)
	if thread != nil {
		s.threads.systemTurn(ctx, user.ID, *thread, "delegation", "Asked *"+agent.Name+"*…", wire(map[string]any{"task_id": task.ID, "agent_id": agent.ID, "run_id": run.ID}))
	}
	return task, nil
}
