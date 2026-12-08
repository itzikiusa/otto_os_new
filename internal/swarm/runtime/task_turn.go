package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"otto/internal/agentrun"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"otto/internal/textutil"
	"otto/internal/transcript"
	"otto/internal/usage"
)

func (h *Host) taskOutPath(id string) string {
	return transcript.JoinPath(h.options.TempDir, "otto-swarm-"+id+".json")
}

// RunTurn owns this dispatch's registration, scratch result and accepted work.
// Re-dispatch cannot unregister a newer generation's cancellation authority.
func (h *Host) RunTurn(parent context.Context, run swarmrepo.SwarmRun) *swarm.SwarmTurnResult {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return nil
	}
	defer release()
	registration := h.runCancels.Register(run.ID)
	defer registration.Close()
	defer os.Remove(h.taskOutPath(run.ID))
	return h.runTurnInner(ctx, run, registration.Flag())
}
func (h *Host) markRunError(ctx context.Context, id, message string) {
	now := chronotime.Now()
	_, _ = h.options.Repository.UpdateRun(ctx, id, swarmrepo.RunPatch{Status: valuePointer("error"), Error: nullablePointer(&message), FinishedAt: nullablePointer(&now)})
	h.EmitRun(ctx, id)
}
func selectedString(raw json.RawMessage, key string) *string {
	var values map[string]json.RawMessage
	if json.Unmarshal(raw, &values) != nil {
		return nil
	}
	var value string
	if string(values[key]) == "null" || json.Unmarshal(values[key], &value) != nil {
		return nil
	}
	return &value
}
func (h *Host) runTurnInner(ctx context.Context, run swarmrepo.SwarmRun, flag *atomic.Bool) *swarm.SwarmTurnResult {
	repo := h.options.Repository
	if current, e := repo.GetRun(ctx, run.ID); e == nil && current.Status != "queued" && current.Status != "running" && current.Status != "waiting" {
		return nil
	}
	row, e := repo.GetSwarm(ctx, run.SwarmID)
	if e != nil {
		h.markRunError(ctx, run.ID, "swarm unavailable: "+e.Error())
		return nil
	}
	agent, e := repo.GetAgent(ctx, run.AgentID)
	if e != nil {
		h.markRunError(ctx, run.ID, "agent unavailable: "+e.Error())
		return nil
	}
	var task *swarmrepo.SwarmTask
	if run.TaskID != nil {
		if value, e := repo.GetTask(ctx, *run.TaskID); e == nil {
			task = &value
		}
	}
	projectID := run.ProjectID
	if task != nil {
		projectID = &task.ProjectID
	}
	var project *swarmrepo.SwarmProject
	if projectID != nil {
		if value, e := repo.GetProject(ctx, *projectID); e == nil {
			project = &value
		}
	}
	owner := swarm.ResolveTurnSession(ctx, repo, row, project, task)
	cwd, e := h.ensureCWDInfo(ctx, row, agent, project)
	if e != nil {
		h.markRunError(ctx, run.ID, "prepare cwd: "+e.Error())
		return nil
	}
	if cwd.Created && cwd.Branch != nil && task != nil {
		base := ""
		if cwd.IntegrationBranch != nil {
			base = *cwd.IntegrationBranch
		}
		metadata, _ := json.Marshal(map[string]any{"event": "worktree_created", "agent_id": agent.ID, "task_id": task.ID, "branch": *cwd.Branch, "base": base, "path": cwd.Path})
		h.SystemPostMeta(ctx, row.ID, &task.ProjectID, &task.ID, "worktree", fmt.Sprintf("🌿 %s created worktree `%s` (base `%s`) for “%s”.", agent.Name, *cwd.Branch, base, task.Title), metadata)
	}
	var managerTitle *string
	if agent.ReportsTo != nil {
		if manager, e := repo.GetAgent(ctx, *agent.ReportsTo); e == nil {
			managerTitle = &manager.Title
		}
	}
	reports := []string{}
	agents, _ := repo.ListAgents(ctx, row.ID)
	for _, member := range agents {
		if member.ReportsTo != nil && *member.ReportsTo == agent.ID {
			reports = append(reports, member.Title)
		}
	}
	identity := swarm.RenderIdentity(row, agent, managerTitle, reports, project, task)
	_ = h.ProvisionAgent(ctx, row, project, agent, identity, cwd.Path)
	messages, _ := repo.BoardForAgent(ctx, row.ID, agent.ID, 12)
	board := make([]string, 0, len(messages))
	for i := len(messages) - 1; i >= 0; i-- {
		message := messages[i]
		who := "user"
		if message.AuthorAgentID != nil {
			who = *message.AuthorAgentID
		}
		board = append(board, fmt.Sprintf("[%s] %s: %s", message.Kind, who, textutil.ClipChars(message.Body, 200)))
	}
	var directive *string
	if run.Result != nil {
		directive = selectedString(*run.Result, "directive")
	}
	if directive == nil && agent.Schedule != nil {
		directive = selectedString(*agent.Schedule, "directive")
	}
	out := h.taskOutPath(run.ID)
	_ = os.Remove(out)
	prompt := swarm.BuildTurnPrompt(agent, task, run.Kind == "planning" || (len(reports) > 0 && run.Kind == "task"), directive, board, out)
	started := chronotime.Now()
	if changed, e := repo.UpdateRunIfStatus(ctx, run.ID, activeRunStatuses, swarmrepo.RunPatch{Status: valuePointer("running"), StartedAt: nullablePointer(&started)}); e == nil && changed == nil {
		return nil
	}
	h.EmitRun(ctx, run.ID)
	outcome := h.options.Turns.RunWithRecoveryFlag(ctx, 2, []time.Duration{3 * time.Second}, flag, nil, func(attemptCtx context.Context, _ uint32) agentrun.RunOutcome {
		work := usage.WorkRef{Origin: valuePointer("swarm")}
		var pid, tid *string
		if task != nil {
			tid = &task.ID
			work.SwarmTaskID = tid
		}
		if project != nil {
			pid = &project.ID
			work.StoryID = project.StoryID
		}
		meta := map[string]any{"source": "swarm", "swarm_id": row.ID, "agent_id": agent.ID, "project_id": pid, "task_id": tid, "run_id": run.ID, "work": work}
		if agent.Model != nil && strings.TrimSpace(*agent.Model) != "" {
			meta["model"] = strings.TrimSpace(*agent.Model)
		}
		raw, _ := json.Marshal(meta)
		title := agent.Title
		if task != nil {
			title = task.Title
		}
		return h.runTaskAttempt(attemptCtx, TaskAttemptRequest{WorkspaceID: row.WorkspaceID, AgentID: agent.ID, Owner: owner, Provider: agent.Provider, CWD: cwd.Path, Title: agent.Name + " · " + title, Meta: raw, Prompt: prompt, OutPath: out, RunID: run.ID}, flag)
	})
	var input, output *int64
	var cost *float64
	if outcome.SessionID != nil {
		if totals := h.SessionUsageTotals(ctx, *outcome.SessionID, &started); totals != nil {
			input = valuePointer(int64(totals.InputTokens))
			output = valuePointer(int64(totals.OutputTokens))
			cost = &totals.CostUSD
		}
	}
	h.detectSharedFiles(ctx, row, agent, task, cwd)
	cleanup := context.WithoutCancel(ctx)
	finished := chronotime.Now()
	var parsed *swarm.SwarmTurnResult
	if outcome.Raw != nil {
		parsed = swarm.ParseTurnResult(*outcome.Raw)
	}
	patch := swarmrepo.RunPatch{SessionID: nullablePointer(outcome.SessionID), TokensInput: &input, TokensOutput: &output, CostUSD: &cost, FinishedAt: nullablePointer(&finished)}
	if parsed != nil {
		summary := parsed.Summary
		if summary == "" {
			summary = "turn " + parsed.Status
		}
		patch.Status = valuePointer("done")
		patch.Summary = nullablePointer(&summary)
		raw, _ := json.Marshal(parsed)
		result := enrichTurnResult(raw, cwd.Path, prompt)
		patch.Result = nullablePointer(&result)
		changed, e := repo.UpdateRunIfStatus(cleanup, run.ID, activeRunStatuses, patch)
		h.EmitRun(cleanup, run.ID)
		if e == nil && changed == nil {
			return nil
		}
		return parsed
	}
	reason := string(outcome.Reason)
	if reason == "" {
		reason = "error"
	}
	status := "error"
	if outcome.Reason == agentrun.Stopped {
		status = "stopped"
	}
	patch.Status = &status
	patch.Error = nullablePointer(&reason)
	result := enrichTurnResult(nil, cwd.Path, prompt)
	patch.Result = nullablePointer(&result)
	_, _ = repo.UpdateRunIfStatus(cleanup, run.ID, activeRunStatuses, patch)
	h.EmitRun(cleanup, run.ID)
	return nil
}
func enrichTurnResult(raw json.RawMessage, cwd, brief string) json.RawMessage {
	object := orderedjson.New()
	if value, e := orderedjson.DecodeMaterialized(raw); e == nil {
		if parsed, ok := value.(*orderedjson.Object); ok {
			object = parsed
		}
	}
	if _, ok := object.Get("cwd"); !ok {
		object.Set("cwd", cwd)
	}
	if _, ok := object.Get("brief"); !ok {
		object.Set("brief", brief)
	}
	out, _ := orderedjson.Marshal(object)
	return out
}
