package runwithotto

import (
	"context"
	"errors"
	"fmt"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/review"
	"time"
)

func anyReviewerFinished(agents []review.AgentState) bool {
	if len(agents) <= 1 {
		return true
	}
	for _, a := range agents[:len(agents)-1] {
		if a.Status == "done" {
			return true
		}
	}
	return false
}
func reviewTerminal(status review.ReviewStatus) bool {
	return status == review.ReviewDone || status == review.ReviewError || status == review.ReviewCancelled
}
func reviewOutcome(status *review.ReviewStatus, budget uint64) error {
	message := "code review status unreadable — finding counts unknown"
	if status != nil {
		switch *status {
		case review.ReviewDone:
			return nil
		case review.ReviewError:
			message = "code review failed — finding counts unknown"
		case review.ReviewCancelled:
			message = "code review was cancelled — finding counts unknown"
		case review.ReviewRunning:
			message = fmt.Sprintf("code review still running after %ds — finding counts unknown", budget)
		}
	}
	return core.Error{Kind: core.Internal, Detail: message}
}

type reviewDeadline struct {
	end       time.Time
	remaining uint64
}

func reviewSecondsChunk(seconds uint64) (time.Duration, uint64) {
	const max = uint64((1<<63 - 1) / int64(time.Second))
	if seconds > max {
		return time.Duration(max) * time.Second, seconds - max
	}
	return time.Duration(seconds) * time.Second, 0
}
func secondsReviewDeadline(seconds uint64) reviewDeadline {
	chunk, left := reviewSecondsChunk(seconds)
	return reviewDeadline{end: time.Now().Add(chunk), remaining: left}
}
func (d *reviewDeadline) expired(now time.Time) bool {
	for !now.Before(d.end) {
		if d.remaining == 0 {
			return true
		}
		chunk, left := reviewSecondsChunk(d.remaining)
		d.remaining = left
		d.end = d.end.Add(chunk)
	}
	return false
}
func waitUntilEvent(ctx context.Context, sub *events.Subscription, id string, check func() bool, safety, total time.Duration) bool {
	return waitUntilEventDeadline(ctx, sub, id, check, safety, reviewDeadline{end: time.Now().Add(total)})
}
func waitUntilEventDeadline(ctx context.Context, sub *events.Subscription, id string, check func() bool, safety time.Duration, deadline reviewDeadline) bool {
	for {
		if check() {
			return true
		}
		now := time.Now()
		if deadline.expired(now) {
			return false
		}
		if ctx.Err() != nil {
			return false
		}
		wakeAt := now.Add(safety)
		if deadline.end.Before(wakeAt) {
			wakeAt = deadline.end
		}
		for {
			wait, cancel := context.WithDeadline(ctx, wakeAt)
			event, err := sub.Recv(wait)
			cancel()
			if ctx.Err() != nil {
				return false
			}
			if err == nil {
				if changed, ok := event.(events.ReviewChanged); ok && changed.ReviewID == id {
					break
				}
				continue
			}
			if errors.Is(err, events.ErrClosed) {
				timer := time.NewTimer(time.Until(wakeAt))
				select {
				case <-ctx.Done():
					timer.Stop()
					return false
				case <-timer.C:
				}
			}
			break // missed events, safety tick or deadline: re-read actual status.
		}
	}
}
func (r *Runtime) pollReview(ctx context.Context, id string, budget uint64) (uint64, uint64, uint64, error) {
	sub := r.o.Events.Subscribe()
	defer sub.Close()
	_ = waitUntilEventDeadline(ctx, sub, id, func() bool {
		status, err := r.reviews.ReviewStatus(ctx, id)
		return err == nil && reviewTerminal(status)
	}, 30*time.Second, secondsReviewDeadline(budget))
	if err := ctx.Err(); err != nil {
		return 0, 0, 0, err
	}
	status, err := r.reviews.ReviewStatus(ctx, id)
	var current *review.ReviewStatus
	if err == nil {
		current = &status
	}
	if err = reviewOutcome(current, budget); err != nil {
		if row, getErr := r.reviews.GetReview(ctx, id); getErr == nil {
			if _, getErr = r.o.Service.gitHost.GetRepo(ctx, row.RepoID); getErr == nil {
				_ = r.o.Reviews.Cancel(ctx, id)
				_ = r.o.Reviews.WaitForReview(ctx, id)
			}
		}
		return 0, 0, 0, err
	}
	if row, err := r.reviews.GetReview(ctx, id); err == nil && !anyReviewerFinished(row.Agents) {
		return 0, 0, 0, core.Error{Kind: core.Internal, Detail: "every code reviewer failed — finding counts unknown (open the review)"}
	}
	total, open, blocker := r.o.Reviews.ReviewFindingsCounts(ctx, id)
	return total, open, blocker, nil
}
