package automation

import (
	"context"
	"errors"
	"fmt"
	"otto/internal/core"
	"otto/internal/workflows"
	"strings"
	"time"
)

func invalid(message string) error { return core.Error{Kind: core.Invalid, Detail: message} }
func (s *ScheduledService) executeWorkflow(ctx context.Context, task ScheduledTask, id string) executionResult {
	if task.WorkflowID == nil || *task.WorkflowID == "" {
		return executionResult{Failure: invalid("workflow task has no workflow_id")}
	}
	repo := workflows.NewStore(s.o.Tasks.store)
	wf, e := repo.Get(ctx, *task.WorkflowID)
	if e != nil {
		var domain core.Error
		if errors.As(e, &domain) && domain.Kind == core.NotFound {
			_, pauseError := s.o.Tasks.Update(ctx, task.ID, ScheduledTaskPatch{Enabled: boolPointer(false)})
			s.log("scheduled task pausing deleted workflow", pauseError)
			return executionResult{Failure: core.Error{Kind: core.NotFound, Detail: "workflow deleted – task paused"}}
		}
		return executionResult{Failure: e}
	}
	if wf.WorkspaceID != task.WorkspaceID {
		return executionResult{Failure: invalid("workflow belongs to a different workspace")}
	}
	if _, e = s.o.Workspaces.Get(ctx, task.WorkspaceID); e != nil {
		return executionResult{Failure: e}
	}
	input, _ := sourceJSON(map[string]any{"trigger": "scheduled_task", "task_id": task.ID, "task_name": task.Name})
	child, e := s.o.Tasks.AdmitWorkflowHandoff(ctx, id, wf.ID, wf.WorkspaceID, input)
	if e != nil {
		return executionResult{Failure: e}
	}
	if child == nil {
		return executionResult{Failure: core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("skipped: a run of workflow \"%s\" is still in progress", wf.Name)}, Skipped: true}
	}
	if _, e = s.o.Workflows.StartAdmitted(ctx, child.ID); e != nil {
		return executionResult{Failure: e, WorkflowRunID: &child.ID}
	}
	return s.waitWorkflow(ctx, wf.Name, child.ID)
}
func boolPointer(v bool) *bool { return &v }
func workflowReport(name string, run workflows.WorkflowRun) string {
	debug := func(s string) string {
		if s == "" {
			return ""
		}
		return strings.ToUpper(s[:1]) + s[1:]
	}
	body := fmt.Sprintf("# Workflow: %s\n\nRun `%s` finished with status **%s**.\n\n---\n\n## Nodes\n\n", name, run.ID, debug(string(run.Status)))
	for _, node := range run.Nodes {
		body += fmt.Sprintf("- `%s` — %s\n", node.NodeID, debug(string(node.Status)))
	}
	if run.Error != nil {
		body += "\n## Error\n\n" + *run.Error + "\n"
	}
	return body
}
func (s *ScheduledService) waitWorkflow(ctx context.Context, name, id string) executionResult {
	repo := workflows.NewStore(s.o.Tasks.store)
	// Register before every durable read. Completion hints avoid polling latency
	// without replacing SQLite authority or the source two-second fallback.
	notified, release := repo.SubscribeRunCompletion(id)
	defer func() { release() }()
	first := true
	for {
		if !first {
			timer := time.NewTimer(2 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return executionResult{Failure: ctx.Err(), WorkflowRunID: &id, Canceled: true}
			case <-notified:
				// Replace only a consumed one-shot hint. A timer fallback keeps
				// its still-open lease registered without allocation churn.
				release()
				notified, release = repo.SubscribeRunCompletion(id)
			case <-timer.C:
			}
			timer.Stop()
		}
		first = false
		if ctx.Err() != nil {
			return executionResult{Failure: ctx.Err(), WorkflowRunID: &id, Canceled: true}
		}
		status, _, e := repo.RunStatus(ctx, id)
		if e != nil {
			continue
		}
		if status == nil {
			return executionResult{Failure: internal("the workflow run disappeared before it finished"), WorkflowRunID: &id}
		}
		if *status != workflows.RunSuccess && *status != workflows.RunError && *status != workflows.RunCanceled {
			continue
		}
		run, e := repo.GetRun(ctx, id)
		if e != nil {
			continue
		}
		report := workflowReport(name, run)
		out := executionResult{Report: &report, WorkflowRunID: &id, Attempts: 1}
		switch *status {
		case workflows.RunCanceled:
			out.Failure = internal(fmt.Sprintf("workflow run %s was canceled before it finished", id))
		case workflows.RunError:
			out.Failure = internal(fmt.Sprintf("workflow run %s finished with errors", id))
		}
		return out
	}
}
