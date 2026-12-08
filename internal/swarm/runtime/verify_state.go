package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/swarmrepo"
)

var standingGoals = [...][2]string{
	{"Reuse existing flows", "Reuse existing flows/utilities instead of generating new ones; prefer extending what's already there."},
	{"No code duplication", "No copy-pasted/duplicated logic; shared logic is factored into one place."},
	{"Follow coding standards", "Follow the project's coding standards, conventions and patterns (match the surrounding code)."},
	{"Use the assigned skill set", "Apply the assigned skills (especially must-use ones) where they're relevant."},
}

func (h *Host) ensureStandingGoals(ctx context.Context, swarm, workspace, author string) {
	existing, _ := h.options.Repository.ListStandingGoals(ctx, swarm)
	if len(existing) > 0 {
		return
	}
	for i, pair := range standingGoals {
		_, _ = h.options.Repository.CreateGoal(ctx, swarmrepo.NewGoal{SwarmID: swarm, WorkspaceID: workspace, Kind: "standing", Title: pair[0], Description: pair[1], MaxRetries: 3, Blocking: true, OrderIdx: int64(i), CreatedBy: author})
	}
}
func (h *Host) EnsureStandingGoals(parent context.Context, swarm, workspace, author string) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return
	}
	defer release()
	h.ensureStandingGoals(ctx, swarm, workspace, author)
}
func (h *Host) AssembleTaskGoals(parent context.Context, task swarmrepo.SwarmTask) []swarmrepo.SwarmGoal {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return []swarmrepo.SwarmGoal{}
	}
	defer release()
	existing, _ := h.options.Repository.ListGoalsForTask(ctx, task.ID)
	if existing == nil {
		existing = []swarmrepo.SwarmGoal{}
	}
	lower := cases.Lower(language.Und)
	have := map[string]struct{}{}
	for _, goal := range existing {
		have[lower.String(goal.Title)] = struct{}{}
	}
	h.ensureStandingGoals(ctx, task.SwarmID, task.WorkspaceID, task.CreatedBy)
	templates, _ := h.options.Repository.ListGoalsForProject(ctx, task.ProjectID)
	standing, _ := h.options.Repository.ListStandingGoals(ctx, task.SwarmID)
	templates = append(templates, standing...)
	// Source snapshots existing titles before copying; it does not extend that
	// set while visiting templates. Preserve that distinction for duplicates.
	for _, template := range templates {
		if _, ok := have[lower.String(template.Title)]; ok {
			continue
		}
		goal, e := h.options.Repository.CreateGoal(ctx, swarmrepo.NewGoal{SwarmID: task.SwarmID, WorkspaceID: task.WorkspaceID, ProjectID: &task.ProjectID, TaskID: &task.ID, Kind: template.Kind, Title: template.Title, Description: template.Description, Metric: template.Metric, Comparator: template.Comparator, TargetValue: template.TargetValue, BlockValue: template.BlockValue, VerifyCmd: template.VerifyCmd, MaxRetries: template.MaxRetries, Blocking: template.Blocking, OrderIdx: template.OrderIdx + 1000, CreatedBy: template.CreatedBy})
		if e == nil {
			existing = append(existing, goal)
		}
	}
	sort.SliceStable(existing, func(i, j int) bool {
		a, b := existing[i], existing[j]
		if (a.Kind == "explicit") != (b.Kind == "explicit") {
			return a.Kind == "explicit"
		}
		if a.OrderIdx != b.OrderIdx {
			return a.OrderIdx < b.OrderIdx
		}
		return a.CreatedAt.Before(b.CreatedAt)
	})
	return existing
}
func (h *Host) TaskHasGoals(parent context.Context, task swarmrepo.SwarmTask) bool {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return false
	}
	defer release()
	if goals, _ := h.options.Repository.ListGoalsForTask(ctx, task.ID); len(goals) > 0 {
		return true
	}
	if goals, _ := h.options.Repository.ListGoalsForProject(ctx, task.ProjectID); len(goals) > 0 {
		return true
	}
	goals, _ := h.options.Repository.ListStandingGoals(ctx, task.SwarmID)
	return len(goals) > 0
}
func (h *Host) ResolveLeader(parent context.Context, swarm, dev string) *swarmrepo.SwarmAgent {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return nil
	}
	defer release()
	agents, e := h.options.Repository.ListAgents(ctx, swarm)
	if e != nil {
		return nil
	}
	byID := func(id string) *swarmrepo.SwarmAgent {
		for _, a := range agents {
			if a.ID == id {
				return &a
			}
		}
		return nil
	}
	if own := byID(dev); own != nil && own.ReportsTo != nil {
		if manager := byID(*own.ReportsTo); manager != nil {
			return manager
		}
	}
	for _, agent := range agents {
		if agent.ID == dev {
			continue
		}
		for _, member := range agents {
			if member.ReportsTo != nil && *member.ReportsTo == agent.ID {
				return &agent
			}
		}
	}
	for _, agent := range agents {
		if agent.ReportsTo == nil {
			return &agent
		}
	}
	return byID(dev)
}
func (h *Host) StopSwarmVerifications(parent context.Context, swarm string) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return
	}
	defer release()
	for _, cancel := range h.options.Control.TakeSwarmVerifications(swarm) {
		cancel.Signal()
		h.killTracked(ctx, cancel)
	}
}
func (h *Host) StopTaskVerification(parent context.Context, id string) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return
	}
	defer release()
	task, e := h.options.Repository.GetTask(ctx, id)
	if e != nil {
		return
	}
	unlock, e := h.options.Control.Operation(ctx, task.SwarmID)
	if e != nil {
		return
	}
	defer unlock()
	if cancel := h.options.Control.TakeVerification(id); cancel != nil {
		cancel.Signal()
		h.killTracked(ctx, cancel)
	}
	_ = h.options.Repository.StopVerificationRuns(ctx, id)
	if changed, e := h.options.Repository.SetTaskStatusIf(ctx, id, []string{"verifying"}, "blocked"); e == nil && changed {
		h.emitTask(ctx, id)
		if task, e = h.options.Repository.GetTask(ctx, id); e == nil {
			metadata, _ := json.Marshal(map[string]string{"event": "verification_stopped"})
			h.SystemPostMeta(ctx, task.SwarmID, &task.ProjectID, &task.ID, "status", fmt.Sprintf("Verification of “%s” was stopped by an operator — task blocked.", task.Title), metadata)
		}
	}
}
