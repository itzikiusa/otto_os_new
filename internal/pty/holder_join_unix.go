//go:build darwin || linux

package pty

import (
	"context"
	"net"
	"time"
)

// HolderChildDone is the completion of the exact exec.Cmd.Wait retained by
// SpawnHeld. Adoption cannot manufacture that authority from a PID or socket.
func (h *Handle) HolderChildDone() <-chan struct{} { return h.state.holderDone }

// ReleaseHolderForShutdown initiates explicit retirement, retaining the reader
// so normal exit/output observers can finish. Detached persistent handles stay
// live. All selected handles must be released before joining any one of them.
func (h *Handle) ReleaseHolderForShutdown() bool {
	s := h.state
	if s.held == nil || s.held.detached.Load() || detachAllHolders.Load() {
		return false
	}
	_ = h.Kill()
	s.held.release()
	return true
}

// WaitHolderShutdown follows ReleaseHolderForShutdown. Its bool reports original
// child ownership, not successful completion: only owned=true AND err=nil proves
// exec.Cmd.Wait has completed. For an adopted nonchild, owned=false AND err=nil
// means only socket-unreachability was observed, never a native-process join.
func (h *Handle) WaitHolderShutdown(ctx context.Context) (bool, error) {
	return waitHolderShutdown(ctx, h.state.holderDone, func(ctx context.Context) error {
		if h.state.held == nil {
			return nil
		}
		observing, cancel := context.WithTimeout(ctx, holderTerminateConfirm)
		defer cancel()
		return waitHolderGoneContext(observing, h.state.held.path)
	})
}

func waitHolderShutdown(ctx context.Context, childDone <-chan struct{}, observe func(context.Context) error) (bool, error) {
	if childDone == nil {
		return false, observe(ctx)
	}
	select {
	case <-childDone:
		return true, nil
	case <-ctx.Done():
		return true, ctx.Err()
	}
}

func waitHolderGoneContext(ctx context.Context, socket string) error {
	dialer := net.Dialer{Timeout: holderHandshakeTimeout}
	for {
		conn, err := dialer.DialContext(ctx, "unix", socket)
		if ctx.Err() != nil {
			if conn != nil {
				conn.Close()
			}
			return ctx.Err()
		}
		if holderGone(err) {
			return nil
		}
		if conn != nil {
			conn.Close()
		}
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
}

// Failed launches also own their original child. Close the readiness pipe before
// joining its existing Wait goroutine; never issue a second exec.Cmd.Wait.
// Callers first permit protocol-driven child termination its existing grace.
func joinFailedHolderWait(childDone <-chan struct{}, kill func() error, closeReader func() error) {
	_ = kill()
	_ = closeReader()
	<-childDone
}
