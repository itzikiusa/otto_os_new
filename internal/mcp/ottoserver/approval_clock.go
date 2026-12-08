package ottoserver

import (
	"context"
	"time"
)

// ApprovalWaitClock scopes deterministic time to the approval receive deadline.
// Nil in RuntimeOptions retains real monotonic time. This dependency never
// changes wire budgets, approval expiry, credentials, execution or IO deadlines.
type ApprovalWaitClock interface {
	Now() time.Time
	WithTimeout(context.Context, time.Duration) (context.Context, context.CancelFunc)
	Sleep(context.Context, time.Duration) error
}
type realApprovalWaitClock struct{}

func (realApprovalWaitClock) Now() time.Time { return time.Now() }
func (realApprovalWaitClock) WithTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, d)
}
func (realApprovalWaitClock) Sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
