// Package ownedtool retains the original installer/ccusage child until its sole
// Wait. It never reconstructs a controller from a recorded PID or process name.
package ownedtool

import (
	"context"
	"errors"
	"log/slog"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"otto/internal/ownedcommand"
	"otto/internal/processidentity"
)

// Only failed original leases remain here. Their command, native notification,
// callbacks and borrowed capture writers stay reachable; a later Wait on that
// same lease can retry proof, never adopt a replacement process.
var retained sync.Map

type Child struct {
	mu            sync.Mutex
	cmd           *exec.Cmd
	notice        *ownedcommand.ExitNotification
	observe       func() (bool, error)
	quiet         func() (bool, error)
	group, direct func() error
	reap          func() (bool, error)
	joined        bool
	result        error
	lost          error
	diagnostic    sync.Once
	diagnose      func(error)
	pause         func(time.Duration)
}

// Started requires the original successful cmd.Start; callers must not Run,
// Wait or install an exec.CommandContext cancellation callback on that command.
func Started(cmd *exec.Cmd) *Child {
	pid := processidentity.PID(cmd.Process.Pid)
	c := &Child{cmd: cmd, notice: ownedcommand.NewChildExitNotification(pid)}
	c.observe = func() (bool, error) { return processidentity.ObserveChildUnreaped(pid) }
	c.quiet = func() (bool, error) { return processidentity.OwnedChildGroupQuiescent(pid) }
	c.group = func() error { return killGroup(cmd) }
	c.direct = func() error {
		exited, err := c.observe()
		if err != nil {
			return ownedcommand.OwnershipError{Err: err}
		}
		if exited {
			return nil
		}
		return cmd.Process.Kill()
	}
	c.reap = func() (bool, error) { err := cmd.Wait(); return cmd.ProcessState != nil, err }
	return c
}

func (c *Child) stop() error {
	if err := ownedcommand.StopObservedGroup(c.observe, c.quiet, func() error {
		return ownedcommand.Retire(func() error { _, err := c.observe(); return err }, c.group, c.direct)
	}); err != nil {
		return err
	}
	return ownedcommand.AwaitGroupQuiescent(c.observe, c.quiet, 5*time.Second)
}

func (c *Child) Wait(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.joined {
		return c.result
	}
	if c.lost != nil {
		return c.lost
	}
	waited, reaped := false, false
	stop := func() error {
		// Source normal completion may leave intentional background work. No
		// future cancellation callback survives this sole Wait, so natural
		// original-child exit is sufficient here; only cancellation retires
		// the owned group and requires quiescence before reap.
		if ctx.Err() == nil {
			exited, err := c.observe()
			if err != nil {
				return ownedcommand.OwnershipError{Err: err}
			}
			if exited {
				return nil
			}
		}
		return c.stop()
	}
	err := ownedcommand.WaitWithNotification(ctx, c.notice, c.observe, stop, func() error {
		waited = true
		var err error
		reaped, err = c.reap()
		return err
	})
	if waited && reaped && !errors.Is(err, syscall.ECHILD) {
		c.joined, c.result = true, err
		retained.Delete(c)
	} else {
		if errors.Is(err, syscall.ECHILD) {
			c.lost = err
		}
		retained.Store(c, struct{}{})
		if waited {
			err = ownedcommand.OwnershipError{Err: errors.Join(err, errors.New("Wait returned no original child exit state"))}
		}
	}
	return err
}

// Waiter is the synchronous lifetime barrier required by these free helpers.
// Join cannot return while its original child/native observer remains unjoined.
type Waiter interface{ Join(context.Context) error }

func (c *Child) isJoined() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.joined
}

// Join keeps the caller and its borrowed resources on the same stack. Each
// retirement attempt uses the same original controller and existing bounded
// native quiescence probe; unsuccessful proof backs off rather than releasing
// the caller. There is no overall retry deadline that fabricates a handoff.
func (c *Child) Join(ctx context.Context) error {
	var first error
	delay := 10 * time.Millisecond
	for {
		err := c.Wait(ctx)
		if first == nil && err != nil {
			first = err
		}
		if c.isJoined() {
			if first != nil {
				return first
			}
			return err
		}
		c.diagnostic.Do(func() {
			if c.diagnose != nil {
				c.diagnose(err)
			} else {
				slog.Error("usage: original child cleanup unproved; holding caller until joined", "error", err)
			}
		})
		if c.pause != nil {
			c.pause(delay)
		} else {
			time.Sleep(delay)
		}
		delay = min(2*delay, time.Second)
	}
}
