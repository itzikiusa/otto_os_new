package runtime

import (
	"context"
	"fmt"

	"otto/internal/core"
	"otto/internal/swarmrepo"
)

// RunTask applies the source manual-run gates under the same lifecycle guard as
// coordinator dispatch and destructive operations. The HTTP caller first checks
// the task workspace's Editor role; this method never invents an acting person.
func (h *Host) RunTask(parent context.Context, id string) (swarmrepo.SwarmRun, error) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return swarmrepo.SwarmRun{}, e
	}
	defer release()
	repo := h.options.Repository
	task, e := repo.GetTask(ctx, id)
	if e != nil {
		return swarmrepo.SwarmRun{}, e
	}
	unlock, e := h.options.Control.Operation(ctx, task.SwarmID)
	if e != nil {
		return swarmrepo.SwarmRun{}, e
	}
	defer unlock()
	row, e := repo.GetSwarm(ctx, task.SwarmID)
	if e != nil {
		return swarmrepo.SwarmRun{}, e
	}
	if task.Status != "todo" && task.Status != "blocked" && task.Status != "backlog" {
		return swarmrepo.SwarmRun{}, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("task is %s — only a todo, blocked or backlog task can be run", task.Status)}
	}
	if row.Status == "aborted" {
		return swarmrepo.SwarmRun{}, core.Error{Kind: core.Conflict, Detail: "swarm is aborted — tasks can't run"}
	}
	// Unlike channel activation this source predicate does not trim whitespace.
	if row.PauseReason != nil && *row.PauseReason != "" {
		return swarmrepo.SwarmRun{}, core.Error{Kind: core.Conflict, Detail: "swarm is paused: " + *row.PauseReason + " — raise the budget and resume first"}
	}
	if blocked, reason := h.BudgetBlocked(ctx, row.WorkspaceID); blocked {
		why := "cap reached"
		if reason != nil {
			why = *reason
		}
		return swarmrepo.SwarmRun{}, core.Error{Kind: core.Invalid, Detail: "Budget exceeded — swarm blocked: " + why}
	}
	if why := h.budgetExceeded(ctx, row); why != nil {
		return swarmrepo.SwarmRun{}, core.Error{Kind: core.Conflict, Detail: "swarm budget exhausted: " + *why}
	}
	agents, _ := repo.ListAgents(ctx, row.ID)
	agent := pickAgentFrom(agents, task)
	if agent == nil {
		return swarmrepo.SwarmRun{}, core.Error{Kind: core.Invalid, Detail: "no active agent to run this task"}
	}
	busy, _ := repo.AgentHasActiveRun(ctx, agent.ID)
	if busy || h.options.Control.AgentUnderVerification(agent.ID) {
		return swarmrepo.SwarmRun{}, core.Error{Kind: core.Conflict, Detail: agent.Name + " is busy with another turn — try again when it finishes"}
	}
	kind := "task"
	if hasReports(agents, agent.ID) && !task.Delegated {
		kind = "planning"
	}
	run, e := repo.ReserveRun(ctx, swarmrepo.NewRun{SwarmID: row.ID, WorkspaceID: row.WorkspaceID, ProjectID: &task.ProjectID, TaskID: &task.ID, AgentID: agent.ID, Kind: kind, Trigger: "manual"}, true)
	if e != nil {
		return swarmrepo.SwarmRun{}, e
	}
	_, _ = repo.BumpTaskAttempt(ctx, id)
	patch := swarmrepo.TaskPatch{Status: valuePointer("in_progress")}
	if task.AssigneeAgentID == nil {
		patch.AssigneeAgentID = nullablePointer(&agent.ID)
	}
	_, _ = repo.UpdateTask(ctx, id, patch)
	h.emitTask(ctx, id)
	h.dispatchTurn(run, task)
	return run, nil
}
