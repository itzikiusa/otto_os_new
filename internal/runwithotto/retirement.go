package runwithotto

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/core"
)

// Retire only proven finished ownership, never a cancelled token alone. Live
// successful sessions remain visible as in source; pruning does not kill them.
func (r *Runtime) retireCompletedOwnership(ctx context.Context) {
	for _, id := range r.engine.ids() {
		if ctx.Err() != nil {
			return
		}
		r.retireOwnedRun(ctx, id)
	}
}
func (r *Runtime) retireOwnedRun(ctx context.Context, id string) {
	if ctx.Err() != nil || r.ctx.Err() != nil || r.engine.IsInflight(id) {
		return
	}
	run, err := r.o.Service.repo.Get(ctx, id)
	if err != nil || !run.Status.Terminal() {
		return
	}
	if run.GoalLoopID != nil {
		if r.o.Goals == nil || !r.o.Goals.Retired(*run.GoalLoopID) {
			return
		}
	}
	if run.ReviewID != nil {
		if r.reviews == nil || r.o.Reviews == nil {
			return
		}
		status, err := r.reviews.ReviewStatus(ctx, *run.ReviewID)
		if err != nil {
			var p core.Error
			if !errors.As(err, &p) || p.Kind != core.NotFound {
				return
			}
		} else if !reviewTerminal(status) {
			return
		}
		// A cancelled wait is a passive try-join: the real review owner returns nil
		// only when no accepted cleanup remains. An active attempt returns an error,
		// so one late worker cannot delay the source supervisor's other scans.
		probe, cancel := context.WithCancel(ctx)
		cancel()
		if err := r.o.Reviews.WaitForReview(probe, *run.ReviewID); err != nil {
			return
		}
	}
	if r.o.Manager == nil {
		return
	}
	sessions, err := r.o.Manager.ListLiveByMeta(ctx, run.WorkspaceID, nil, "run_id", id)
	if err != nil {
		return
	}
	for _, session := range sessions {
		var meta struct {
			Source string `json:"source"`
		}
		if json.Unmarshal(session.Meta, &meta) == nil && (meta.Source == "run_with_otto" || meta.Source == "pr-draft") {
			return
		}
	}
	r.engine.retireOwnedIfIdle(id)
}
