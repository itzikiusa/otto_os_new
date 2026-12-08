package runwithotto

import (
	"context"
	"encoding/json"
	"log/slog"
)

func (r *Runtime) stopOwnedWork(ctx context.Context, run Run) {
	if run.ReviewID != nil {
		if _, err := r.reviews.GetReview(ctx, *run.ReviewID); err == nil {
			_ = r.o.Reviews.Cancel(ctx, *run.ReviewID)
			if err := r.o.Reviews.WaitForReview(ctx, *run.ReviewID); err != nil {
				slog.Warn("join review on run cancel", "run", run.ID, "error", err)
			}
		}
	}
	if run.GoalLoopID != nil {
		if err := r.o.Goals.Stop(ctx, *run.GoalLoopID); err != nil {
			slog.Warn("stop goal loop on run cancel", "run", run.ID, "error", err)
		}
		if err := r.o.Goals.WaitRetired(ctx, *run.GoalLoopID); err != nil {
			slog.Warn("join goal loop on run cancel", "run", run.ID, "error", err)
		}
	}
	r.stopRunSessions(ctx, run.WorkspaceID, run.ID)
}
func (r *Runtime) stopRunSessions(ctx context.Context, workspace, id string) int {
	sessions, err := r.o.Manager.ListLiveByMeta(ctx, workspace, nil, "run_id", id)
	if err != nil {
		slog.Warn("list run sessions on cancel", "run", id, "error", err)
		return 0
	}
	stopped := 0
	for _, session := range sessions {
		var meta struct {
			Source string `json:"source"`
		}
		if json.Unmarshal(session.Meta, &meta) != nil || meta.Source != "run_with_otto" && meta.Source != "pr-draft" {
			continue
		}
		if err = r.o.Manager.KillSession(ctx, session.ID); err != nil {
			slog.Warn("kill run session", "run", id, "session", session.ID, "error", err)
		} else {
			stopped++
		}
	}
	return stopped
}
