package automation

import (
	"context"
	"log/slog"
	"otto/internal/events"
	"time"
)

// SettleGoalStatus is the source five-attempt durable status boundary. Callers
// emit only the status actually stored when this reports failure.
func SettleGoalStatus(ctx context.Context, repo *GoalLoopsRepo, bus *events.Bus, id string, status GoalLoopStatus, summary, failure *string) error {
	if repo == nil || bus == nil {
		return internal("goal status settlement requires the actual repository and event bus")
	}
	var last error
	for attempt := 0; attempt < 5; attempt++ {
		if last = repo.Finalize(ctx, id, status, summary, failure); last == nil {
			return nil
		}
		slog.Warn("goal loop status write failed", "loop_id", id, "status", status, "attempt", attempt+1, "error", last)
		if attempt < 4 && !scheduledSleep(ctx, time.Duration(attempt+1)*200*time.Millisecond) {
			break
		}
	}
	if last == nil {
		last = internal("goal loop status write failed")
	}
	_, _ = bus.Publish(events.Notice{Level: "error", Title: "Couldn’t save the goal loop’s result", Body: last.Error()})
	return last
}
