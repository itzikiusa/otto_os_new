package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"log/slog"
	"otto/internal/events"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"otto/internal/textutil"
	"strconv"
	"strings"
)

const maxHandoffHops int64 = 3
const maxOpenAgentTasks = 60
const pausedRunReason = "paused"

func lowerText(value string) string { return cases.Lower(language.Und).String(value) }
func labelStrings(raw json.RawMessage) []string {
	var values []json.RawMessage
	_ = json.Unmarshal(raw, &values)
	out := []string{}
	for _, raw := range values {
		var s string
		if string(raw) != "null" && json.Unmarshal(raw, &s) == nil {
			out = append(out, s)
		}
	}
	return out
}
func hasLabel(raw json.RawMessage, label string) bool {
	for _, value := range labelStrings(raw) {
		if value == label {
			return true
		}
	}
	return false
}
func taskHops(task swarmrepo.SwarmTask) int64 {
	for _, label := range labelStrings(task.Labels) {
		if raw, ok := strings.CutPrefix(label, "hops:"); ok {
			if n, e := strconv.ParseInt(raw, 10, 64); e == nil {
				return n
			}
		}
	}
	return 0
}
func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		x, y := a[i], b[i]
		if x >= 'A' && x <= 'Z' {
			x += 'a' - 'A'
		}
		if y >= 'A' && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}
func pickAgentFrom(agents []swarmrepo.SwarmAgent, task swarmrepo.SwarmTask) *swarmrepo.SwarmAgent {
	if task.AssigneeAgentID != nil {
		for _, a := range agents {
			if a.ID == *task.AssigneeAgentID && a.SwarmID == task.SwarmID && a.Status == "active" {
				return &a
			}
		}
	}
	return bestFitFrom(agents, lowerText(task.Title+" "+task.Description))
}
func bestFitFrom(agents []swarmrepo.SwarmAgent, hay string) *swarmrepo.SwarmAgent {
	var selected *swarmrepo.SwarmAgent
	var score int32
	for _, agent := range agents {
		if agent.Status != "active" {
			continue
		}
		n := swarm.AgentFitScore(agent, hay)
		if selected == nil || n >= score {
			copy := agent
			selected = &copy
			score = n
		}
	}
	return selected
}
func (h *Host) bestFitAgent(ctx context.Context, swarmID, hay string) *string {
	agents, e := h.options.Repository.ListAgents(ctx, swarmID)
	if e != nil {
		return nil
	}
	if selected := bestFitFrom(agents, lowerText(hay)); selected != nil {
		return &selected.ID
	}
	return nil
}
func (h *Host) resolveAgentByTitle(ctx context.Context, swarmID, title string) *string {
	want := lowerText(strings.TrimSpace(title))
	agents, e := h.options.Repository.ListAgents(ctx, swarmID)
	if e != nil {
		return nil
	}
	for _, agent := range agents {
		if lowerText(agent.Title) == want {
			return &agent.ID
		}
	}
	for _, agent := range agents {
		got := lowerText(agent.Title)
		if strings.Contains(got, want) || strings.Contains(want, got) {
			return &agent.ID
		}
	}
	return nil
}
func (h *Host) systemPost(ctx context.Context, task swarmrepo.SwarmTask, kind, body string) {
	h.SystemPostMeta(ctx, task.SwarmID, &task.ProjectID, &task.ID, kind, body, json.RawMessage(`{}`))
}
func (h *Host) createAgentTask(ctx context.Context, origin swarmrepo.SwarmTask, run swarmrepo.SwarmRun, hops int64, title, description string, assignee *string, label string) {
	repo := h.options.Repository
	existing, _ := repo.ListTasks(ctx, origin.ProjectID)
	source := "source-run:" + run.ID
	for _, task := range existing {
		if asciiEqualFold(strings.TrimSpace(task.Title), strings.TrimSpace(title)) && hasLabel(task.Labels, source) {
			return
		}
	}
	open := []swarmrepo.SwarmTask{}
	want := lowerText(strings.TrimSpace(title))
	for _, task := range existing {
		if task.Status != "done" && task.Status != "cancelled" {
			open = append(open, task)
			if lowerText(strings.TrimSpace(task.Title)) == want {
				return
			}
		}
	}
	if len(open) >= maxOpenAgentTasks {
		h.systemPost(ctx, origin, "escalation", fmt.Sprintf("Board full (%d open tasks) — dropping agent-created “%s”. Close or prune tasks to resume.", len(open), textutil.ClipChars(title, 60)))
		return
	}
	if assignee == nil {
		assignee = h.bestFitAgent(ctx, origin.SwarmID, title+" "+description)
	}
	labels, _ := json.Marshal([]string{label, fmt.Sprintf("hops:%d", hops), source})
	task, e := repo.CreateTask(ctx, swarmrepo.NewTask{ProjectID: origin.ProjectID, SwarmID: origin.SwarmID, WorkspaceID: origin.WorkspaceID, Title: title, Description: description, AssigneeAgentID: assignee, Status: "todo", Priority: "medium", DependsOn: json.RawMessage(`[]`), Labels: labels, CreatedBy: run.AgentID})
	if e == nil {
		h.emitTask(ctx, task.ID)
	}
}
func (h *Host) escalateChain(ctx context.Context, task swarmrepo.SwarmTask, what string) {
	body := fmt.Sprintf("Handoff chain from “%s” exceeded %d hops (%s) — not creating another task. A human (or the manager) should decide how to proceed.", task.Title, maxHandoffHops, what)
	h.systemPost(ctx, task, "escalation", body)
	_, _ = h.options.Events.Publish(events.Notice{Level: "warn", Title: "Swarm handoff chain capped", Body: textutil.ClipChars(body, 160)})
}
func (h *Host) attemptCeilingReached(ctx context.Context, task swarmrepo.SwarmTask) bool {
	attempts := task.Attempts
	if row, e := h.options.Repository.GetTask(ctx, task.ID); e == nil {
		attempts = row.Attempts
	}
	ceiling := int64(3)
	if row, e := h.options.Repository.GetSwarm(ctx, task.SwarmID); e == nil {
		ceiling = max(int64(1), row.MaxAttempts)
	}
	return attempts >= ceiling
}
func (h *Host) blockForAttempts(ctx context.Context, task swarmrepo.SwarmTask) {
	attempts := task.Attempts
	if row, e := h.options.Repository.GetTask(ctx, task.ID); e == nil {
		attempts = row.Attempts
	}
	_, _ = h.options.Repository.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: valuePointer("blocked")})
	h.emitTask(ctx, task.ID)
	body := fmt.Sprintf("Task “%s” blocked after %d attempt(s) without completing — needs a human.", task.Title, attempts)
	h.systemPost(ctx, task, "escalation", body)
	_, _ = h.options.Events.Publish(events.Notice{Level: "warn", Title: "Swarm task blocked (attempts)", Body: textutil.ClipChars(body, 160)})
}
func (h *Host) createSubtasks(ctx context.Context, parent swarmrepo.SwarmTask, subs []swarm.TurnSubtask) {
	repo := h.options.Repository
	existing, _ := repo.ListTasks(ctx, parent.ProjectID)
	titles := map[string]struct{}{}
	open := 0
	for _, task := range existing {
		isOpen := task.Status != "done" && task.Status != "cancelled"
		if isOpen {
			open++
		}
		if isOpen || (task.ParentTaskID != nil && *task.ParentTaskID == parent.ID) {
			titles[lowerText(strings.TrimSpace(task.Title))] = struct{}{}
		}
	}
	hops := taskHops(parent)
	for i, sub := range subs {
		if strings.TrimSpace(sub.Title) == "" {
			continue
		}
		title := lowerText(strings.TrimSpace(sub.Title))
		if _, ok := titles[title]; ok {
			continue
		}
		titles[title] = struct{}{}
		if open >= maxOpenAgentTasks {
			h.systemPost(ctx, parent, "escalation", fmt.Sprintf("Board full (%d open tasks) — dropping remaining subtasks of “%s”.", open, parent.Title))
			break
		}
		var assignee *string
		if sub.AssigneeRole != nil && *sub.AssigneeRole != "" {
			assignee = h.resolveAgentByTitle(ctx, parent.SwarmID, *sub.AssigneeRole)
		}
		if assignee == nil {
			assignee = h.bestFitAgent(ctx, parent.SwarmID, sub.Title+" "+sub.Description)
		}
		priority := "medium"
		if sub.Priority != nil && *sub.Priority != "" {
			priority = *sub.Priority
		}
		labels := []string{}
		if hops > 0 {
			labels = append(labels, fmt.Sprintf("hops:%d", hops))
		}
		raw, _ := json.Marshal(labels)
		task, e := repo.CreateTask(ctx, swarmrepo.NewTask{ProjectID: parent.ProjectID, SwarmID: parent.SwarmID, WorkspaceID: parent.WorkspaceID, Title: sub.Title, Description: sub.Description, AssigneeAgentID: assignee, Status: "todo", Priority: priority, ParentTaskID: &parent.ID, DependsOn: json.RawMessage(`[]`), Labels: raw, OrderIdx: int64(i), CreatedBy: parent.CreatedBy})
		if e == nil {
			open++
			h.emitTask(ctx, task.ID)
		}
	}
}
func (h *Host) enqueueReviews(ctx context.Context, task swarmrepo.SwarmTask, run swarmrepo.SwarmRun, result swarm.SwarmTurnResult) int {
	repo := h.options.Repository
	var manager *string
	if agent, e := repo.GetAgent(ctx, run.AgentID); e == nil {
		manager = agent.ReportsTo
	}
	created := 0
	for i, review := range result.Reviews {
		origin := fmt.Sprintf("review-source:%s:%d", run.ID, i)
		existing, _ := repo.ListTasks(ctx, task.ProjectID)
		seen := false
		for _, candidate := range existing {
			if hasLabel(candidate.Labels, origin) {
				seen = true
				break
			}
		}
		if seen {
			created++
			continue
		}
		reviewer := h.resolveAgentByTitle(ctx, task.SwarmID, review.ReviewerRole)
		if reviewer == nil {
			reviewer = manager
		}
		if reviewer == nil {
			continue
		}
		labels, _ := json.Marshal([]string{"review", origin})
		_, _ = repo.CreateTask(ctx, swarmrepo.NewTask{ProjectID: task.ProjectID, SwarmID: task.SwarmID, WorkspaceID: task.WorkspaceID, Title: "Review: " + textutil.ClipChars(task.Title, 60), Description: fmt.Sprintf("Review the work of %s on “%s”. Artifact: %s. Reply with a `review` board post and a result.", run.AgentID, task.Title, review.Of), AssigneeAgentID: reviewer, Status: "todo", Priority: "high", ParentTaskID: &task.ID, DependsOn: json.RawMessage(`[]`), Labels: labels, CreatedBy: run.AgentID})
		created++
	}
	if created > 0 {
		h.systemPost(ctx, task, "review_request", fmt.Sprintf("Review requested on “%s”.", task.Title))
	}
	return created
}

// RouteResultInner mirrors the source hidden testing seam. Production dispatch
// uses RouteResult's operation gate and persisted routing checkpoint.
func (h *Host) RouteResultInner(parent context.Context, run swarmrepo.SwarmRun, task swarmrepo.SwarmTask, result *swarm.SwarmTurnResult) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return
	}
	defer release()
	h.routeResultInner(ctx, run, task, result)
}
func (h *Host) routeResultInner(ctx context.Context, run swarmrepo.SwarmRun, task swarmrepo.SwarmTask, result *swarm.SwarmTurnResult) {
	repo := h.options.Repository
	current, e := repo.GetTask(ctx, task.ID)
	if e != nil {
		return
	}
	sameAssignee := func(a, b *string) bool { return (a == nil && b == nil) || (a != nil && b != nil && *a == *b) }
	reassigned := !sameAssignee(current.AssigneeAgentID, task.AssigneeAgentID) && (current.AssigneeAgentID == nil || *current.AssigneeAgentID != run.AgentID)
	recoveringReview := current.Status == "in_review" && result != nil && len(result.Reviews) > 0
	if (current.Status != "in_progress" && !recoveringReview) || reassigned {
		outcome := "ended without a result"
		if result != nil {
			outcome = "finished"
			if result.Summary != "" {
				outcome = "finished (" + textutil.ClipChars(result.Summary, 160) + ")"
			}
		}
		changed := current.Status
		if reassigned {
			changed = "reassigned"
		}
		h.systemPost(ctx, task, "status", fmt.Sprintf("A run for “%s” %s, but the task was changed meanwhile (%s) — left as you set it.", task.Title, outcome, changed))
		return
	}
	if result == nil {
		if now, e := repo.GetRun(ctx, run.ID); e == nil && now.Status == "stopped" {
			paused := now.Error != nil && *now.Error == pausedRunReason
			if paused {
				_ = repo.RefundTaskAttempt(ctx, task.ID)
			}
			status := "blocked"
			if paused {
				status = "todo"
			}
			_, _ = repo.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: &status})
			h.emitTask(ctx, task.ID)
			if !paused {
				h.systemPost(ctx, task, "status", fmt.Sprintf("Run for “%s” was stopped — the task is parked as blocked; move it back to To do to run it again.", task.Title))
			}
			return
		}
		if h.attemptCeilingReached(ctx, task) {
			h.blockForAttempts(ctx, task)
		} else {
			_, _ = repo.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: valuePointer("todo")})
			h.emitTask(ctx, task.ID)
			h.systemPost(ctx, task, "status", fmt.Sprintf("Run for “%s” did not complete — will retry.", task.Title))
		}
		return
	}
	for _, concern := range result.Concerns {
		if strings.TrimSpace(concern.Text) == "" {
			continue
		}
		h.systemPost(ctx, task, "concern", fmt.Sprintf("[%s] %s", concern.Severity, concern.Text))
		_, _ = h.options.Events.Publish(events.Notice{Level: "warn", Title: "Swarm concern raised", Body: textutil.ClipChars(concern.Text, 160)})
	}
	if run.Kind == "planning" {
		status := "in_progress"
		if len(result.Subtasks) == 0 {
			status = "todo"
		}
		_, _ = repo.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: &status, Delegated: valuePointer(true)})
		if len(result.Subtasks) > 0 {
			h.createSubtasks(ctx, task, result.Subtasks)
		}
		h.emitTask(ctx, task.ID)
		return
	}
	var manager *string
	agentName := "an agent"
	if agent, e := repo.GetAgent(ctx, run.AgentID); e == nil {
		manager = agent.ReportsTo
		agentName = agent.Name
	}
	hops := taskHops(task) + 1
	if len(result.Subtasks) > 0 {
		if manager != nil {
			if hops <= maxHandoffHops {
				var listing strings.Builder
				for _, sub := range result.Subtasks {
					fmt.Fprintf(&listing, "- %s: %s\n", sub.Title, textutil.ClipChars(sub.Description, 160))
				}
				h.createAgentTask(ctx, task, run, hops, "Triage proposal from "+agentName+": "+textutil.ClipChars(task.Title, 50), fmt.Sprintf("While working “%s”, an IC proposed new subtasks. As the manager, delegate the ones that serve the plan and DROP the rest.\n\n%s", task.Title, listing.String()), manager, "proposal")
			} else {
				h.escalateChain(ctx, task, "subtask proposal")
			}
		} else {
			h.createSubtasks(ctx, task, result.Subtasks)
		}
	}
	for _, handoff := range result.Handoffs {
		if strings.TrimSpace(handoff.ToRole) == "" {
			continue
		}
		if hops > maxHandoffHops {
			h.escalateChain(ctx, task, "handoff to "+handoff.ToRole)
			continue
		}
		if manager != nil {
			h.createAgentTask(ctx, task, run, hops, "Triage handoff → "+handoff.ToRole+": "+textutil.ClipChars(handoff.Brief, 50), fmt.Sprintf("Handoff raised from “%s” aimed at “%s”. As the manager, decide: delegate it (as a subtask, to the right report) if it serves the plan, or close this task with status done to drop it.\n\n%s", task.Title, handoff.ToRole, handoff.Brief), manager, "handoff")
		} else {
			h.createAgentTask(ctx, task, run, hops, "Handoff: "+textutil.ClipChars(handoff.Brief, 60), handoff.Brief, h.resolveAgentByTitle(ctx, task.SwarmID, handoff.ToRole), "handoff")
		}
	}
	var artifact *string
	for _, item := range result.Artifacts {
		if item.Path != nil {
			artifact = item.Path
			break
		}
		if item.URL != nil {
			artifact = item.URL
			break
		}
	}
	switch result.Status {
	case "done":
		if len(result.Reviews) > 0 {
			_, _ = repo.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: valuePointer("in_review"), ResultRef: &artifact})
			if h.enqueueReviews(ctx, task, run, *result) == 0 {
				_, _ = repo.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: valuePointer("done")})
				h.completeParentIfDone(ctx, task)
				h.systemPost(ctx, task, "status", fmt.Sprintf("No reviewer could be found for “%s” — completed without review.", task.Title))
			}
		} else if h.TaskHasGoals(ctx, task) {
			_, _ = repo.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: valuePointer("verifying"), ResultRef: &artifact, AssigneeAgentID: nullablePointer(&run.AgentID)})
			h.emitTask(ctx, task.ID)
			h.StartVerification(task, run.AgentID)
			return
		} else {
			_, _ = repo.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: valuePointer("done"), ResultRef: &artifact})
			h.completeParentIfDone(ctx, task)
		}
	case "needs_review":
		_, _ = repo.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: valuePointer("in_review"), ResultRef: &artifact})
		if h.enqueueReviews(ctx, task, run, *result) == 0 {
			_, _ = repo.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: valuePointer("blocked")})
			h.systemPost(ctx, task, "status", fmt.Sprintf("“%s” needs a review but no reviewer could be found — blocked for a human.", task.Title))
		}
	case "blocked":
		_, _ = repo.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: valuePointer("blocked")})
	default:
		if h.attemptCeilingReached(ctx, task) {
			h.blockForAttempts(ctx, task)
		} else {
			_, _ = repo.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: valuePointer("todo")})
		}
	}
	h.emitTask(ctx, task.ID)
	if result.Summary != "" {
		h.systemPost(ctx, task, "status", task.Title+" — "+textutil.ClipChars(result.Summary, 240))
	}
}
func (h *Host) RouteResult(parent context.Context, run swarmrepo.SwarmRun, task swarmrepo.SwarmTask, result *swarm.SwarmTurnResult) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return
	}
	defer release()
	unlock, e := h.options.Control.Operation(ctx, task.SwarmID)
	if e != nil {
		return
	}
	defer unlock()
	if current, e := h.options.Repository.GetRun(ctx, run.ID); e == nil && current.Result != nil {
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(*current.Result, &fields)
		if string(fields["_routing_complete"]) == "1" {
			return
		}
	}
	completed := result != nil
	if completed {
		if row, e := h.options.Repository.GetSwarm(ctx, task.SwarmID); e != nil || row.Status != "active" {
			return
		}
	}
	h.routeResultInner(ctx, run, task, result)
	if completed {
		if current, e := h.options.Repository.GetTask(ctx, task.ID); e == nil && current.Status == "in_progress" && current.Delegated {
			if done, e := h.options.Repository.ChildrenComplete(ctx, task.ID); e == nil && done {
				_, _ = h.options.Repository.SetTaskStatusIf(ctx, task.ID, []string{"in_progress"}, "done")
				h.emitTask(ctx, task.ID)
				h.completeParentIfDone(ctx, current)
			}
		}
		if e := h.options.Repository.FinishTaskRouting(ctx, run.ID); e != nil {
			slog.Warn("checkpoint swarm result routing", "run", run.ID, "error", e)
		}
	}
}
func (h *Host) RecoverCompletedResults(parent context.Context, swarmID string) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return
	}
	defer release()
	pending, e := h.options.Repository.PendingTaskResults(ctx, swarmID)
	if e != nil {
		slog.Warn("recover swarm results", "swarm", swarmID, "error", e)
		return
	}
	for _, run := range pending {
		if run.TaskID == nil || run.Result == nil {
			continue
		}
		task, e := h.options.Repository.GetTask(ctx, *run.TaskID)
		if e != nil {
			continue
		}
		if result := swarm.ParseTurnResult(string(*run.Result)); result != nil {
			h.RouteResult(ctx, run, task, result)
		}
	}
}
