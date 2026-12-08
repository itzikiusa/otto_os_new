package runtime

import (
	"context"

	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/swarmrepo"
)

// These runtime mutations are called only after the HTTP adapter's source
// workspace-role check. The shared lifecycle operation guard prevents a turn
// settlement from interleaving with destructive board or swarm mutations.
type ClearProjectResult struct {
	OK              bool   `json:"ok"`
	RunsStopped     int    `json:"runs_stopped"`
	TasksDeleted    uint64 `json:"tasks_deleted"`
	MessagesDeleted uint64 `json:"messages_deleted"`
}

func (h *Host) haltRuns(ctx context.Context, ids []string) {
	for _, id := range ids {
		h.runCancels.Signal(id)
		if row, e := h.options.Repository.GetRun(ctx, id); e == nil && row.SessionID != nil {
			_ = h.options.Manager.KillSession(ctx, *row.SessionID)
		}
	}
}
func (h *Host) DeleteSwarm(parent context.Context, id string) error {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return e
	}
	defer release()
	row, e := h.options.Repository.GetSwarm(ctx, id)
	if e != nil {
		return e
	}
	unlock, e := h.options.Control.Operation(ctx, id)
	if e != nil {
		return e
	}
	defer unlock()
	h.StopCoordinator(id)
	h.StopSwarmVerifications(ctx, id)
	stopped, e := h.options.Repository.StopActiveRuns(ctx, id)
	if e != nil {
		return e
	}
	h.haltRuns(ctx, stopped)
	if e = h.options.Repository.DeleteSwarm(ctx, id); e != nil {
		return e
	}
	for _, session := range h.swarmSessionIDs(ctx, row.WorkspaceID, id) {
		_ = h.options.Manager.KillSession(ctx, session)
	}
	return nil
}
func (h *Host) DeleteProject(parent context.Context, id string) error {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return e
	}
	defer release()
	project, e := h.options.Repository.GetProject(ctx, id)
	if e != nil {
		return e
	}
	unlock, e := h.options.Control.Operation(ctx, project.SwarmID)
	if e != nil {
		return e
	}
	defer unlock()
	stopped, e := h.options.Repository.StopActiveRunsForProject(ctx, id)
	if e != nil {
		return e
	}
	h.haltRuns(ctx, stopped)
	if e = h.options.Repository.DeleteProject(ctx, id); e != nil {
		return e
	}
	for _, run := range stopped {
		h.EmitRun(ctx, run)
	}
	return nil
}
func (h *Host) ClearProject(parent context.Context, id string) (ClearProjectResult, error) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return ClearProjectResult{}, e
	}
	defer release()
	project, e := h.options.Repository.GetProject(ctx, id)
	if e != nil {
		return ClearProjectResult{}, e
	}
	unlock, e := h.options.Control.Operation(ctx, project.SwarmID)
	if e != nil {
		return ClearProjectResult{}, e
	}
	defer unlock()
	stopped, e := h.options.Repository.StopActiveRunsForProject(ctx, id)
	if e != nil {
		return ClearProjectResult{}, e
	}
	h.haltRuns(ctx, stopped)
	for _, run := range stopped {
		h.EmitRun(ctx, run)
	}
	tasks, messages, e := h.options.Repository.ClearProjectBoard(ctx, id)
	if e != nil {
		return ClearProjectResult{}, e
	}
	_, _ = h.options.Events.Publish(events.SwarmProjectCleared{WorkspaceID: project.WorkspaceID, SwarmID: project.SwarmID, ProjectID: id})
	return ClearProjectResult{OK: true, RunsStopped: len(stopped), TasksDeleted: tasks, MessagesDeleted: messages}, nil
}
func (h *Host) StopRun(parent context.Context, id string) (swarmrepo.SwarmRun, error) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return swarmrepo.SwarmRun{}, e
	}
	defer release()
	run, e := h.options.Repository.GetRun(ctx, id)
	if e != nil {
		return swarmrepo.SwarmRun{}, e
	}
	unlock, e := h.options.Control.Operation(ctx, run.SwarmID)
	if e != nil {
		return swarmrepo.SwarmRun{}, e
	}
	defer unlock()
	h.runCancels.Signal(id)
	now := chronotime.Now()
	stopped, _ := h.options.Repository.UpdateRunIfStatus(ctx, id, activeRunStatuses, swarmrepo.RunPatch{Status: valuePointer("stopped"), FinishedAt: nullablePointer(&now)})
	if stopped != nil && stopped.SessionID != nil {
		_ = h.options.Manager.KillSession(ctx, *stopped.SessionID)
	}
	h.EmitRun(ctx, id)
	return h.options.Repository.GetRun(ctx, id)
}
