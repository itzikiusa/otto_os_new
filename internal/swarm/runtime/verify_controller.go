package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"otto/internal/chronotime"
	"otto/internal/identity"
	"otto/internal/swarm"
	"otto/internal/swarm/control"
	"otto/internal/swarmrepo"
)

// StartVerification reserves the actual controller generation synchronously,
// then starts owned background work. Close fences admission and joins it.
func (h *Host) StartVerification(task swarmrepo.SwarmTask, dev string) bool {
	ctx, release, e := h.admitOperation(h.ctx)
	if e != nil {
		return false
	}
	guard, ok := h.options.Control.AdmitVerification(task.ID, dev, task.SwarmID)
	if !ok {
		release()
		return false
	}
	go func() {
		defer release()
		defer guard.Close()
		if e := h.runVerificationController(ctx, task, dev, guard.Cancel); e != nil {
			slog.Warn("swarm verification controller error", "task", task.ID, "error", e)
			unlock, e := h.options.Control.Operation(ctx, task.SwarmID)
			if e != nil {
				return
			}
			defer unlock()
			if guard.Cancel.Cancelled() {
				return
			}
			_, _ = h.options.Repository.SetTaskStatusIf(ctx, task.ID, []string{"verifying"}, "blocked")
			h.emitTask(ctx, task.ID)
		}
	}()
	return true
}
func (h *Host) holdVerification(ctx context.Context, task swarmrepo.SwarmTask, cancel *control.CancelState, detail string) error {
	unlock, e := h.options.Control.Operation(ctx, task.SwarmID)
	if e != nil {
		return e
	}
	defer unlock()
	if cancel.Cancelled() {
		return nil
	}
	changed, e := h.options.Repository.SetTaskStatusIf(ctx, task.ID, []string{"verifying"}, "blocked")
	if e != nil {
		return e
	}
	if changed {
		h.emitTask(ctx, task.ID)
		h.SystemPostMeta(ctx, task.SwarmID, &task.ProjectID, &task.ID, "status", detail, json.RawMessage(`{"event":"verify_tree_mismatch"}`))
	}
	return nil
}
func (h *Host) completeParentIfDone(ctx context.Context, task swarmrepo.SwarmTask) {
	if task.ParentTaskID == nil {
		return
	}
	if complete, e := h.options.Repository.ChildrenComplete(ctx, *task.ParentTaskID); e != nil || !complete {
		return
	}
	parent, e := h.options.Repository.GetTask(ctx, *task.ParentTaskID)
	if e != nil {
		return
	}
	if (parent.Status == "in_progress" && parent.Delegated) || parent.Status == "in_review" {
		_, _ = h.options.Repository.UpdateTask(ctx, parent.ID, swarmrepo.TaskPatch{Status: valuePointer("done")})
		h.emitTask(ctx, parent.ID)
		h.completeParentIfDone(ctx, parent)
	}
}
func (h *Host) runVerificationController(ctx context.Context, task swarmrepo.SwarmTask, devID string, cancel *control.CancelState) error {
	repo := h.options.Repository
	row, e := repo.GetSwarm(ctx, task.SwarmID)
	if e != nil {
		return e
	}
	project, e := repo.GetProject(ctx, task.ProjectID)
	if e != nil {
		return e
	}
	workspace, e := h.workspaces.Get(ctx, row.WorkspaceID)
	if e != nil {
		return e
	}
	dev, e := repo.GetAgent(ctx, devID)
	if e != nil {
		return e
	}
	leader := h.ResolveLeader(ctx, row.ID, devID)
	if leader == nil {
		leader = &dev
	}
	expected, branch := h.AgentWorktree(row, dev, project)
	integration := swarm.IntegrationBranchName(row, project)
	stored, e := h.recordedTaskCWD(ctx, task, devID)
	if verificationLookupUnreadable(e) {
		return h.holdVerification(ctx, task, cancel, "Verification held: the turn directory lookup failed, so this task stays blocked until it can be read.")
	}
	cwd, e := h.ensureCWDInfo(ctx, row, dev, &project)
	if e != nil {
		return e
	}
	tree := chooseVerificationTree(stored, expected, branch, integration, cwd)
	switch tree.Kind {
	case verificationNoMerge:
		unlock, e := h.options.Control.Operation(ctx, task.SwarmID)
		if e != nil {
			return e
		}
		defer unlock()
		current, e := repo.GetSwarm(ctx, task.SwarmID)
		if cancel.Cancelled() || e != nil || current.Status != "active" {
			return nil
		}
		if changed, e := repo.SetTaskStatusIf(ctx, task.ID, []string{"verifying"}, "done"); e != nil {
			return e
		} else if changed {
			h.emitTask(ctx, task.ID)
			h.completeParentIfDone(ctx, task)
		}
		return nil
	case verificationHold:
		return h.holdVerification(ctx, task, cancel, "Verification held: the turn's directory does not match the worktree that would be merged.")
	}
	goals := h.AssembleTaskGoals(ctx, task)
	user := identity.User{ID: swarm.ActingUser(ctx, repo, row, &project, &task), Username: "swarm", DisplayName: "Swarm", IsRoot: false, Disabled: false, CreatedAt: chronotime.Now()}
	ops := &verificationOps{host: h, workspace: workspace, user: user, swarm: row, project: project, task: task, leader: *leader, dev: dev, cwd: tree.CWD, agentBranch: tree.Branch, integrationBranch: tree.Integration, cancel: cancel}
	summary := swarm.RunVerification(ctx, goals, ops)
	if summary.Cancelled {
		return nil
	}
	status := "done"
	if summary.Blocked {
		status = "blocked"
	}
	unlock, e := h.options.Control.Operation(ctx, task.SwarmID)
	if e != nil {
		return e
	}
	defer unlock()
	if !ops.current(ctx) {
		return nil
	}
	changed, e := repo.SetTaskStatusIf(ctx, task.ID, []string{"verifying"}, status)
	if e != nil {
		return e
	}
	if !changed {
		return nil
	}
	h.emitTask(ctx, task.ID)
	if status == "done" {
		h.completeParentIfDone(ctx, task)
	}
	passed, warned, unmet := 0, 0, 0
	for _, result := range summary.Results {
		switch result.Status {
		case "passed":
			passed++
		case "warned":
			warned++
		case "unmet":
			unmet++
		}
	}
	mergeNote := ""
	if summary.MergeStatus != nil {
		mergeNote = " · merge: " + *summary.MergeStatus
	}
	body := fmt.Sprintf("Goal verification for “%s” complete: %d passed, %d warned, %d unmet%s.", task.Title, passed, warned, unmet, mergeNote)
	metadata, _ := json.Marshal(struct {
		Event  string  `json:"event"`
		Passed int     `json:"passed"`
		Warned int     `json:"warned"`
		Unmet  int     `json:"unmet"`
		Merge  *string `json:"merge"`
	}{"verification_complete", passed, warned, unmet, summary.MergeStatus})
	h.SystemPostMeta(ctx, row.ID, &task.ProjectID, &task.ID, "status", body, metadata)
	h.NotifyOrigin(ctx, project, body)
	return nil
}
func (h *Host) RecoverVerifications(parent context.Context, swarmID string) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return
	}
	defer release()
	unlock, e := h.options.Control.Operation(ctx, swarmID)
	if e != nil {
		return
	}
	defer unlock()
	row, e := h.options.Repository.GetSwarm(ctx, swarmID)
	if e != nil || row.Status != "active" {
		return
	}
	tasks, _ := h.options.Repository.ListTasksForSwarm(ctx, swarmID)
	for _, task := range tasks {
		if task.Status != "verifying" || h.options.Control.IsVerifying(task.ID) {
			continue
		}
		if task.AssigneeAgentID == nil {
			_, _ = h.options.Repository.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: valuePointer("blocked")})
			continue
		}
		h.StartVerification(task, *task.AssigneeAgentID)
	}
}
