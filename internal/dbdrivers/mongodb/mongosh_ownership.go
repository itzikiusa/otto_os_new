package mongodb

import (
	"context"
	"errors"
	"os/exec"
	"otto/internal/ownedcommand"
	"otto/internal/processidentity"
	"syscall"
	"time"
)

// The same original child, exit notification and borrowed pipes remain owned
// until a positively fenced sole Wait joins them. No context watcher reaps it.
type mongoshOwnership struct {
	observe   func() (bool, error)
	quiescent func() (bool, error)
	group     func() error
	direct    func() error
	drain     func()
	wait      func() (bool, error)
}

func newMongoshOwnership(cmd *exec.Cmd, drain func()) (*ownedcommand.ExitNotification, mongoshOwnership) {
	pid := processidentity.PID(cmd.Process.Pid)
	observe := func() (bool, error) { return processidentity.ObserveChildUnreaped(pid) }
	return ownedcommand.NewChildExitNotification(pid), mongoshOwnership{
		observe:   observe,
		quiescent: func() (bool, error) { return processidentity.OwnedChildGroupQuiescent(pid) },
		group:     func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) },
		direct: func() error {
			exited, err := observe()
			if err != nil || exited {
				return err
			}
			return cmd.Process.Kill()
		},
		drain: drain,
		wait: func() (bool, error) {
			err := cmd.Wait()
			return cmd.ProcessState != nil && !errors.Is(err, syscall.ECHILD), err
		},
	}
}

func mongoshWaitAttempt(ctx context.Context, notification *ownedcommand.ExitNotification, o mongoshOwnership) (bool, error) {
	stop := func() error {
		err := ownedcommand.StopObservedGroup(o.observe, o.quiescent, func() error {
			return ownedcommand.Retire(func() error { _, err := o.observe(); return err }, o.group, o.direct)
		})
		if err != nil {
			return err
		}
		return ownedcommand.AwaitGroupQuiescent(o.observe, o.quiescent, 5*time.Second)
	}
	joined := false
	err := ownedcommand.WaitWithNotification(ctx, notification, o.observe, stop, func() error {
		o.drain()
		var waitErr error
		joined, waitErr = o.wait()
		return waitErr
	})
	if !joined && err == nil {
		err = ownedcommand.OwnershipError{Err: errors.New("mongosh Wait returned no original child exit state")}
	}
	return joined, err
}

func mongoshWaitOwned(ctx context.Context, notification *ownedcommand.ExitNotification, o mongoshOwnership) error {
	delay := 10 * time.Millisecond
	for {
		joined, err := mongoshWaitAttempt(ctx, notification, o)
		if joined {
			return err
		}
		// A failed proof never releases the script, TLS files, pipes or the
		// caller's DB operation lease. Retry this original owner, even after
		// cancellation; the caller reports its original deadline once joined.
		time.Sleep(delay)
		delay = min(delay*2, time.Second)
	}
}
