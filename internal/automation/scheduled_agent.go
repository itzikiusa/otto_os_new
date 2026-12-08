package automation

import (
	"context"
	"fmt"
	"os"
	"otto/internal/agentrun"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/skillinline"
	"path/filepath"
	"strings"
	"time"
)

func component(id string) string {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\\x00") {
		return "invalid"
	}
	return id
}
func (s *ScheduledService) taskDir(id string) string {
	return filepath.Join(s.o.DataDir, "scheduled", component(id))
}
func (s *ScheduledService) execute(ctx context.Context, task ScheduledTask, id string, c *scheduledControl) executionResult {
	if task.Kind == "workflow" {
		return s.executeWorkflow(ctx, task, id)
	}
	select {
	case s.permits <- struct{}{}:
	case <-ctx.Done():
		return executionResult{Failure: ctx.Err(), Canceled: true}
	}
	defer func() { <-s.permits }()
	if ctx.Err() != nil {
		return executionResult{Failure: ctx.Err(), Canceled: true}
	}
	cwd, e := s.resolveCWD(ctx, task)
	if e != nil {
		return executionResult{Failure: e}
	}
	if strings.TrimSpace(task.Provider) == "shell" {
		return s.executeShell(ctx, task, cwd)
	}
	prompt := WrapPrompt(task.Name, task.Prompt)
	if task.Skill != nil && *task.Skill != "" {
		prompt = skillinline.Compose(s.o.Skills.Resolve(*task.Skill), prompt)
	}
	// Source isolation uses the existing deterministic orchestrator before owner
	// validation or session creation, including owner-created non-claude tasks.
	offline := s.o.Orchestrator.OfflineE2E()
	if offline || task.CreatedBy == nil || *task.CreatedBy == "" {
		if !offline && !HeadlessFallbackOK(task.Provider) {
			return executionResult{Failure: invalid(fmt.Sprintf("scheduled task '%s' uses provider '%s' but has no owner to open a session under; non-claude providers require an owning user", task.Name, task.Provider))}
		}
		var model *string
		if strings.TrimSpace(task.Model) != "" {
			model = &task.Model
		}
		body, e := s.o.Orchestrator.RunAgent(ctx, prompt, cwd, model, 600*time.Second)
		return executionResult{Report: &body, Attempts: 1, Failure: e}
	}
	ws, e := s.o.Workspaces.Get(ctx, task.WorkspaceID)
	if e != nil {
		return executionResult{Failure: e}
	}
	path := filepath.Join(s.taskDir(task.ID), component(id)+".report.md")
	_ = os.MkdirAll(filepath.Dir(path), 0755)
	_ = os.Remove(path)
	defer os.Remove(path)
	augmented := AugmentReportPrompt(prompt, path)
	s.log("scheduled task trust", s.o.Trust.Ensure(task.Provider, cwd))
	attempts := int64(0)
	var sid *string
	maxAttempts := int64(6)
	if task.MaxRetries < 5 {
		maxAttempts = max(1, task.MaxRetries+1)
	}
	outcome := s.o.Runs.RunWithRecovery(ctx, uint32(maxAttempts), []time.Duration{3 * time.Second, 10 * time.Second, 20 * time.Second}, nil, func(ctx context.Context, _ uint32) agentrun.RunOutcome {
		attempts++
		_ = os.Remove(path)
		metadata := map[string]any{"source": "scheduled_task", "task_id": task.ID, "run_id": id}
		if model := strings.TrimSpace(task.Model); model != "" {
			metadata["model"] = model
		}
		raw, _ := sourceJSON(metadata)
		title := "Scheduled: " + task.Name
		row, e := s.o.Manager.Create(ctx, ws, *task.CreatedBy, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &task.Provider, Title: &title, CWD: &cwd, Meta: raw}, nil)
		if e != nil {
			s.log("scheduled task create session", e)
			return agentrun.RunOutcome{Reason: agentrun.CreateFailed}
		}
		sid = &row.ID
		s.remember(c, row.ID)
		_ = s.o.Tasks.SetRunSession(context.Background(), id, row.ID)
		// Startup is service-owned and joined even when cancellation lands inside
		// provision. A late-started session is still captured and killed on Stop.
		if ctx.Err() != nil {
			return agentrun.RunOutcome{SessionID: sid, Reason: agentrun.Stopped}
		}
		s.o.Manager.SubmitPrompt(ctx, row.ID, augmented)
		return s.o.Runs.WatchForResult(ctx, agentrun.WatchRequest{SessionID: row.ID, Provider: task.Provider, ProviderSessionID: row.ProviderSessionID, CWD: cwd, OutPath: path, Timeout: 600 * time.Second, WaitingIdle: 60 * time.Second, StuckIdle: 300 * time.Second})
	})
	result := executionResult{SessionID: sid, Attempts: max(attempts, 1)}
	if outcome.Reason == agentrun.Stopped {
		result.Failure = internal("stopped from Otto before it finished")
		result.Canceled = true
		return result
	}
	if outcome.Errored() {
		reason := string(outcome.Reason)
		if reason == "" {
			reason = "unknown"
		}
		result.Failure = internal(fmt.Sprintf("agent run failed after %d attempt(s): %s", result.Attempts, reason))
		return result
	}
	body := ""
	if outcome.Raw != nil {
		body = *outcome.Raw
	}
	if strings.TrimSpace(body) == "" {
		result.Failure = internal("agent produced an empty report")
		return result
	}
	result.Report = &body
	return result
}
