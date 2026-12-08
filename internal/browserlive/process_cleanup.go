package browserlive

import "context"

// ProcessCleanupOwner retains an original child and its CDP transport when
// startup fails. A caller deadline only limits waiting; it never drops cleanup.
// Runtime hosts retain this lease from the returned error until cleanup joins.
type ProcessCleanupOwner interface {
	CleanupDone() <-chan struct{}
	WaitCleanup(context.Context) error
}
type failedProcessCleanup struct {
	child ChromeChild
	conn  *CDPConn
	done  chan struct{}
}

func beginFailedProcessCleanup(launched *Launched) *failedProcessCleanup {
	owner := &failedProcessCleanup{child: launched.Child, conn: launched.Conn, done: make(chan struct{})}
	// Keep the source's immediate kill attempt, using only the retained handle.
	_ = owner.child.Kill()
	go func() {
		defer close(owner.done)
		owner.conn.Shutdown()
		<-owner.child.Done()
		_ = owner.child.Wait(context.Background())
		_ = owner.conn.Close(context.Background())
	}()
	return owner
}
func (o *failedProcessCleanup) CleanupDone() <-chan struct{} { return o.done }
func (o *failedProcessCleanup) WaitCleanup(ctx context.Context) error {
	select {
	case <-o.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type processSetupFailure struct {
	cause error
	owner *failedProcessCleanup
}

func (e *processSetupFailure) Error() string                         { return e.cause.Error() }
func (e *processSetupFailure) Unwrap() error                         { return e.cause }
func (e *processSetupFailure) CleanupDone() <-chan struct{}          { return e.owner.CleanupDone() }
func (e *processSetupFailure) WaitCleanup(ctx context.Context) error { return e.owner.WaitCleanup(ctx) }
