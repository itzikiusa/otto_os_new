package runtime

import (
	"context"
	"fmt"
	"otto/internal/core"
	"otto/internal/swarmrepo"
	"strings"
)

type ActivatePolicy uint8

const (
	ActivateUserStart ActivatePolicy = iota
	ActivateResume
	ActivateChannel
)

func (h *Host) channelStartRefused(ctx context.Context, id, workspace string) *string {
	row, e := h.options.Repository.GetSwarm(ctx, id)
	if e != nil {
		return valuePointer(fmt.Sprintf("its status could not be read (%s) — not started", e))
	}
	if row.Status == "aborted" {
		return valuePointer("it was aborted — start it from Otto")
	}
	if row.PauseReason != nil && strings.TrimSpace(*row.PauseReason) != "" {
		return valuePointer("it is paused (" + *row.PauseReason + ") — resume it from Otto")
	}
	if blocked, reason := h.BudgetBlocked(ctx, workspace); blocked {
		why := "cap reached"
		if reason != nil {
			why = *reason
		}
		return valuePointer("the workspace budget is exceeded (" + why + ")")
	}
	return nil
}

// Activate is the single source transition used by explicit start/resume,
// channel launch and Product discovery. Callers own route authorization.
func (h *Host) Activate(parent context.Context, workspace, id string, policy ActivatePolicy) (swarmrepo.Swarm, error) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return swarmrepo.Swarm{}, e
	}
	defer release()
	unlock, e := h.options.Control.Operation(ctx, id)
	if e != nil {
		return swarmrepo.Swarm{}, e
	}
	defer unlock()
	switch policy {
	case ActivateUserStart, ActivateResume:
		if blocked, reason := h.BudgetBlocked(ctx, workspace); blocked {
			what := "swarm blocked"
			if policy == ActivateResume {
				what = "swarm resume blocked"
			}
			why := "cap reached"
			if reason != nil {
				why = *reason
			}
			return swarmrepo.Swarm{}, core.Error{Kind: core.Invalid, Detail: "Budget exceeded — " + what + ": " + why}
		}
	case ActivateChannel:
		if why := h.channelStartRefused(ctx, id, workspace); why != nil {
			return swarmrepo.Swarm{}, core.Error{Kind: core.Conflict, Detail: *why}
		}
	default:
		return swarmrepo.Swarm{}, core.Error{Kind: core.Invalid, Detail: "unknown swarm activation policy"}
	}
	if e = h.options.Repository.SetSwarmStatus(ctx, id, "active"); e != nil {
		return swarmrepo.Swarm{}, e
	}
	h.SetPaused(id, false)
	h.StartCoordinator(id)
	h.emitStatus(workspace, id, "active")
	return h.options.Repository.GetSwarm(ctx, id)
}
func (h *Host) Pause(parent context.Context, workspace, id string) (swarmrepo.Swarm, error) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return swarmrepo.Swarm{}, e
	}
	defer release()
	unlock, e := h.options.Control.Operation(ctx, id)
	if e != nil {
		return swarmrepo.Swarm{}, e
	}
	defer unlock()
	if e = h.options.Repository.SetSwarmStatus(ctx, id, "paused"); e != nil {
		return swarmrepo.Swarm{}, e
	}
	h.SetPaused(id, true)
	h.StopSwarmVerifications(ctx, id)
	h.stopRunsForPause(ctx, id)
	for _, session := range h.swarmSessionIDs(ctx, workspace, id) {
		_ = h.options.Manager.Suspend(ctx, session)
	}
	h.emitStatus(workspace, id, "paused")
	return h.options.Repository.GetSwarm(ctx, id)
}
func (h *Host) Abort(parent context.Context, workspace, id string) (swarmrepo.Swarm, error) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return swarmrepo.Swarm{}, e
	}
	defer release()
	unlock, e := h.options.Control.Operation(ctx, id)
	if e != nil {
		return swarmrepo.Swarm{}, e
	}
	defer unlock()
	if e = h.options.Repository.SetSwarmStatus(ctx, id, "aborted"); e != nil {
		return swarmrepo.Swarm{}, e
	}
	h.StopCoordinator(id)
	h.StopSwarmVerifications(ctx, id)
	stopped, e := h.options.Repository.StopActiveRuns(ctx, id)
	if e != nil {
		return swarmrepo.Swarm{}, e
	}
	for _, run := range stopped {
		h.runCancels.Signal(run)
	}
	for _, session := range h.swarmSessionIDs(ctx, workspace, id) {
		_ = h.options.Manager.KillSession(ctx, session)
	}
	h.emitStatus(workspace, id, "aborted")
	return h.options.Repository.GetSwarm(ctx, id)
}
