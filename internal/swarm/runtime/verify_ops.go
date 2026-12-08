package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/swarm"
	"otto/internal/swarm/control"
	"otto/internal/swarmrepo"
	"otto/internal/textutil"
	"otto/internal/workspaces"
)

type verificationOps struct {
	host                                *Host
	workspace                           workspaces.Workspace
	user                                identity.User
	swarm                               swarmrepo.Swarm
	project                             swarmrepo.SwarmProject
	task                                swarmrepo.SwarmTask
	leader, dev                         swarmrepo.SwarmAgent
	cwd, agentBranch, integrationBranch string
	cancel                              *control.CancelState
}

var _ swarm.VerifyOps = (*verificationOps)(nil)

func (o *verificationOps) current(ctx context.Context) bool {
	if o.cancel.Cancelled() {
		return false
	}
	task, te := o.host.options.Repository.GetTask(ctx, o.task.ID)
	row, se := o.host.options.Repository.GetSwarm(ctx, o.swarm.ID)
	current := te == nil && task.Status == "verifying" && task.AssigneeAgentID != nil && *task.AssigneeAgentID == o.dev.ID && se == nil && row.Status == "active"
	if !current {
		o.cancel.Signal()
	}
	return current
}
func (o *verificationOps) Cancelled() bool { return o.cancel.Cancelled() }
func (o *verificationOps) OverBudget(ctx context.Context) bool {
	return o.host.IsOverBudget(ctx, o.swarm.ID)
}
func (o *verificationOps) VerifyGoal(ctx context.Context, goal swarmrepo.SwarmGoal, scrutiny uint32) *swarm.Verdict {
	if !o.current(ctx) || o.OverBudget(ctx) {
		o.cancel.Signal()
		return nil
	}
	prompt := swarm.VerifyPrompt(goal, o.integrationBranch, scrutiny)
	title := fmt.Sprintf("Verify: %s · %s", textutil.ClipChars(goal.Title, 40), textutil.ClipChars(o.task.Title, 30))
	raw, _ := o.host.RunSwarmAgent(ctx, MetaTurnRequest{Workspace: o.workspace, User: o.user, SwarmID: o.swarm.ID, ProjectID: &o.project.ID, TaskID: &o.task.ID, AgentID: o.leader.ID, Provider: o.leader.Provider, Model: o.leader.Model, Kind: "verify", Title: title, CWD: o.cwd, Prompt: prompt, TranscriptOK: swarm.VerdictOK}, o.cancel)
	if raw == nil {
		return nil
	}
	return swarm.ParseVerdict(*raw)
}
func (o *verificationOps) RequestFix(ctx context.Context, goal swarmrepo.SwarmGoal, v swarm.Verdict) swarm.FixOutcome {
	title := fmt.Sprintf("Fix: %s · %s", textutil.ClipChars(goal.Title, 40), textutil.ClipChars(o.task.Title, 30))
	valid := func(text string) bool {
		_, ok := textutil.ExtractJSONRawWhere(text, func(raw string) bool { _, e := orderedjson.Decode([]byte(raw)); return e == nil })
		return ok
	}
	raw, _ := o.host.RunSwarmAgent(ctx, MetaTurnRequest{Workspace: o.workspace, User: o.user, SwarmID: o.swarm.ID, ProjectID: &o.project.ID, TaskID: &o.task.ID, AgentID: o.dev.ID, Provider: o.dev.Provider, Model: o.dev.Model, Kind: "fix", Title: title, CWD: o.cwd, Prompt: swarm.FixPrompt(goal, v), TranscriptOK: valid}, o.cancel)
	if raw != nil {
		return swarm.FixCompleted
	}
	return swarm.FixFailed
}
func (o *verificationOps) MergeBack(ctx context.Context) string {
	unlock, e := o.host.options.Control.Operation(ctx, o.swarm.ID)
	if e != nil {
		return "cancelled"
	}
	defer unlock()
	if !o.current(ctx) {
		return "cancelled"
	}
	outcome := o.host.MergeTaskBranch(ctx, o.swarm, o.project, o.agentBranch)
	var body string
	switch outcome.Status {
	case "merged":
		body = fmt.Sprintf("✅ merged `%s` → `%s`.", o.agentBranch, outcome.IntegrationBranch)
	case "up_to_date":
		body = fmt.Sprintf("`%s` already integrated into `%s`.", o.agentBranch, outcome.IntegrationBranch)
	case "conflicts":
		files := ""
		for i, file := range outcome.ConflictedFiles {
			if i >= 8 {
				break
			}
			if i > 0 {
				files += ", "
			}
			files += "`" + file + "`"
		}
		body = fmt.Sprintf("❌ merge conflict merging `%s` → `%s` on %d file(s): %s. A fix task was created.", o.agentBranch, outcome.IntegrationBranch, len(outcome.ConflictedFiles), files)
	default:
		note := ""
		if outcome.Note != nil {
			note = *outcome.Note
		}
		body = fmt.Sprintf("⚠️ merge of `%s` did not complete: %s", o.agentBranch, note)
	}
	kind := "merge"
	if outcome.Status == "conflicts" || outcome.Status == "error" {
		kind = "concern"
	}
	metadata, _ := json.Marshal(struct {
		Event             string   `json:"event"`
		Status            string   `json:"status"`
		Branch            string   `json:"branch"`
		IntegrationBranch string   `json:"integration_branch"`
		Files             []string `json:"files"`
	}{"merge", outcome.Status, o.agentBranch, outcome.IntegrationBranch, outcome.ConflictedFiles})
	o.host.SystemPostMeta(ctx, o.swarm.ID, &o.project.ID, &o.task.ID, kind, body, metadata)
	if outcome.Status == "conflicts" {
		files := ""
		for i, file := range outcome.ConflictedFiles {
			if i > 0 {
				files += ", "
			}
			files += file
		}
		_, _ = o.host.options.Repository.CreateTask(ctx, swarmrepo.NewTask{ProjectID: o.project.ID, SwarmID: o.swarm.ID, WorkspaceID: o.swarm.WorkspaceID, Title: "Resolve merge conflict: " + textutil.ClipChars(o.task.Title, 50), Description: fmt.Sprintf("Merging `%s` into `%s` conflicts on: %s. Resolve the conflicts so the work can integrate.", o.agentBranch, outcome.IntegrationBranch, files), AssigneeAgentID: &o.dev.ID, Status: "todo", Priority: "high", ParentTaskID: &o.task.ID, DependsOn: json.RawMessage(`[]`), Labels: json.RawMessage(`["merge-conflict"]`), CreatedBy: o.task.CreatedBy})
	}
	return outcome.Status
}
func (o *verificationOps) emitGoal(ctx context.Context, id string) {
	goal, e := o.host.options.Repository.GetGoal(ctx, id)
	if e != nil {
		return
	}
	raw, e := swarm.MarshalModelJSON(goal)
	if e == nil {
		_, _ = o.host.options.Events.Publish(events.SwarmGoalUpdated{WorkspaceID: o.swarm.WorkspaceID, SwarmID: o.swarm.ID, TaskID: &o.task.ID, Goal: raw})
	}
}
func (o *verificationOps) Record(ctx context.Context, goal swarmrepo.SwarmGoal, status string, iterations int64, v *swarm.Verdict) {
	unlock, e := o.host.options.Control.Operation(ctx, o.swarm.ID)
	if e != nil {
		return
	}
	defer unlock()
	if !o.current(ctx) {
		return
	}
	patch := swarmrepo.GoalPatch{Status: &status, Iterations: &iterations}
	if v != nil {
		raw, _ := json.Marshal(v)
		patch.Verdict = nullablePointer(valuePointer(json.RawMessage(raw)))
	}
	_, _ = o.host.options.Repository.UpdateGoalMaterializedVerdict(ctx, goal.ID, patch)
	o.emitGoal(ctx, goal.ID)
}
func (o *verificationOps) RecordIterations(ctx context.Context, goal swarmrepo.SwarmGoal, iterations int64) {
	unlock, e := o.host.options.Control.Operation(ctx, o.swarm.ID)
	if e != nil {
		return
	}
	defer unlock()
	if !o.current(ctx) {
		return
	}
	_, _ = o.host.options.Repository.UpdateGoal(ctx, goal.ID, swarmrepo.GoalPatch{Status: valuePointer("verifying"), Iterations: &iterations})
	o.emitGoal(ctx, goal.ID)
}
func (o *verificationOps) PostVerdict(ctx context.Context, goal swarmrepo.SwarmGoal, v swarm.Verdict) {
	icon := "🔎⚠️"
	if v.TargetMet {
		icon = "🔎✅"
	} else if v.Blocker {
		icon = "🔎❌"
	}
	measured := ""
	if v.Measured != nil {
		measured = " (measured: " + *v.Measured + ")"
	}
	body := fmt.Sprintf("%s Goal “%s”%s: %s", icon, goal.Title, measured, textutil.ClipChars(v.Summary, 240))
	metadata := orderedjson.New()
	metadata.Set("event", "verify")
	metadata.Set("goal_id", goal.ID)
	metadata.Set("verdict", v)
	raw, _ := orderedjson.Marshal(metadata)
	o.host.systemPostMaterializedMeta(ctx, o.swarm.ID, &o.project.ID, &o.task.ID, "verify", body, raw)
}
func (o *verificationOps) Escalate(ctx context.Context, goal swarmrepo.SwarmGoal, reason string) {
	body := fmt.Sprintf("🚫 Goal “%s” %s (after %d attempt(s)).", goal.Title, reason, goal.MaxRetries)
	metadata, _ := json.Marshal(map[string]string{"event": "goal_unmet", "goal_id": goal.ID, "reason": reason})
	o.host.SystemPostMeta(ctx, o.swarm.ID, &o.project.ID, &o.task.ID, "escalation", body, metadata)
	_, _ = o.host.options.Events.Publish(events.Notice{Level: "warn", Title: "Swarm goal could not be achieved", Body: textutil.ClipChars(body, 160)})
	o.host.NotifyOrigin(ctx, o.project, body)
}
func (h *Host) systemPostMaterializedMeta(ctx context.Context, swarmID string, project, task *string, kind, body string, metadata json.RawMessage) {
	row, e := h.options.Repository.GetSwarm(ctx, swarmID)
	if e != nil {
		return
	}
	message, e := h.options.Repository.CreateMessageMaterializedMeta(ctx, swarmrepo.NewMessage{SwarmID: swarmID, WorkspaceID: row.WorkspaceID, ProjectID: project, TaskID: task, Kind: kind, Body: body, Meta: metadata})
	if e != nil {
		return
	}
	raw, e := json.Marshal(message)
	if e == nil {
		_, _ = h.options.Events.Publish(events.SwarmMessagePosted{WorkspaceID: row.WorkspaceID, SwarmID: swarmID, Message: raw})
	}
}
