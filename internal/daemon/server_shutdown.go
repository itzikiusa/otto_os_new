package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// ErrShutdownRetained means original daemon resources remain owned because
// shutdown has not yet proved that every borrower joined. It never means that
// it is safe to close the Store/profile lock or to exit an owned daemon process.
var ErrShutdownRetained = errors.New("daemon shutdown retains original resources")

type serverShutdownAttempt struct {
	done chan struct{}
	err  error
}

// serverShutdown is constructed from the actual App, Store and profile lock by
// Run. Callback fields are private; callers cannot substitute a different owner
// on retry. Its one cleanup worker remains owned when a waiter times out.
type serverShutdown struct {
	mu               sync.Mutex
	closeApplication func() bool
	closeStore       func() error
	closeProfile     func() error
	next             int
	finalErr         error
	attempt          *serverShutdownAttempt
}

func (o *serverShutdown) Close(ctx context.Context) error {
	if ctx == nil {
		return errors.New("shutdown waiter context is required")
	}
	o.mu.Lock()
	if o.next == 3 {
		result := o.finalErr
		o.mu.Unlock()
		return result
	}
	if err := ctx.Err(); err != nil {
		o.mu.Unlock()
		return errors.Join(ErrShutdownRetained, err)
	}
	attempt := o.attempt
	if attempt != nil {
		select {
		case <-attempt.done:
			if attempt.err != nil {
				attempt = nil
			}
		default:
		}
	}
	if attempt == nil {
		attempt = &serverShutdownAttempt{done: make(chan struct{})}
		o.attempt = attempt
		go o.clean(attempt)
	}
	o.mu.Unlock()
	select {
	case <-ctx.Done():
		o.mu.Lock()
		complete := o.next == 3
		finalErr := o.finalErr
		o.mu.Unlock()
		if complete {
			return finalErr
		}
		return errors.Join(ErrShutdownRetained, ctx.Err())
	case <-attempt.done:
		return attempt.err
	}
}
func (o *serverShutdown) clean(attempt *serverShutdownAttempt) {
	o.mu.Lock()
	step := o.next
	o.mu.Unlock()
	if step == 0 {
		if !o.closeApplication() {
			o.mu.Lock()
			attempt.err = errors.Join(ErrShutdownRetained, errors.New("application borrowers have not proved shutdown"))
			close(attempt.done)
			o.mu.Unlock()
			return
		}
		o.mu.Lock()
		o.next = 1
		o.mu.Unlock()
	}
	// Native/domain borrowers are proved joined. Preserve the original outer
	// error reporting: attempt both Store and profile close, return their I/O
	// errors rather than treating a completed close as a retained native lease.
	stateErr := o.closeStore()
	profileErr := o.closeProfile()
	o.mu.Lock()
	o.next = 3
	o.finalErr = errors.Join(stateErr, profileErr)
	attempt.err = o.finalErr
	close(attempt.done)
	o.mu.Unlock()
}

// RetryShutdown is a context-bounded observer/retry of the SAME retained
// shutdown owner. It does not transfer ownership to the caller or release Run.
func (s *Server) RetryShutdown(ctx context.Context) error {
	s.mu.RLock()
	owner := s.shutdown
	ready := s.shutdownReady
	s.mu.RUnlock()
	if owner == nil || !ready {
		return fmt.Errorf("%w: application shutdown ownership is not established", ErrShutdownRetained)
	}
	return owner.Close(ctx)
}

// Run must remain the authoritative process owner until proof: every real CLI
// and desktop caller treats its return as permission to end the daemon process.
// A failed attempt is reported once, then retried with bounded idle CPU. Explicit
// RetryShutdown waiters may return at their own deadlines while this owner stays.
func waitServerShutdown(owner *serverShutdown, logger *slog.Logger, pause func()) error {
	if logger == nil {
		logger = slog.Default()
	}
	warned := false
	for {
		err := owner.Close(context.Background())
		if !errors.Is(err, ErrShutdownRetained) {
			return err
		}
		if !warned {
			logger.Warn("daemon shutdown incomplete; retaining original application, state and profile lock until cleanup joins", "error", err)
			warned = true
		}
		pause()
	}
}
func (s *Server) drainShutdown(owner *serverShutdown) error {
	return waitServerShutdown(owner, s.options.Logger, func() { timer := time.NewTimer(time.Second); defer timer.Stop(); <-timer.C })
}
