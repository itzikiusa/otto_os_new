// Package gitrun joins the simple hardened Git consumers without os/exec's
// context watcher issuing a raw group signal after its Process.Wait.
package gitrun

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"otto/internal/ownedcommand"
	"otto/internal/processidentity"
	"reflect"
	"sync"
	"syscall"
	"time"
)

type childLease struct {
	mu                 sync.Mutex
	cmd                *exec.Cmd
	notification       *ownedcommand.ExitNotification
	observeFn          func() (bool, error)
	quietFn            func() (bool, error)
	groupFn, directFn  func() error
	waitFn             func() (bool, error)
	drainFn, closeIOFn func()
	joined             bool
	waitAttempted      bool
	result             error
	lost               error
}

func (c *childLease) observe() (bool, error) {
	if c.observeFn != nil {
		return c.observeFn()
	}
	return processidentity.ObserveChildUnreaped(processidentity.PID(c.cmd.Process.Pid))
}
func (c *childLease) retire() error {
	quiet := c.quietFn
	if quiet == nil {
		quiet = func() (bool, error) {
			return processidentity.OwnedChildGroupQuiescent(processidentity.PID(c.cmd.Process.Pid))
		}
	}
	group := c.groupFn
	if group == nil {
		group = func() error { return killGroup(c.cmd) }
	}
	direct := func() error {
		exited, e := c.observe()
		if e != nil {
			return e
		}
		if exited {
			return nil
		}
		if c.directFn != nil {
			return c.directFn()
		}
		return c.cmd.Process.Kill()
	}
	if e := ownedcommand.StopObservedGroup(c.observe, quiet, func() error {
		return ownedcommand.Retire(func() error { _, e := c.observe(); return e }, group, direct)
	}); e != nil {
		return e
	}
	return ownedcommand.AwaitGroupQuiescent(c.observe, quiet, 5*time.Second)
}
func (c *childLease) finish(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.joined {
		return c.result
	}
	if c.lost != nil {
		return c.lost
	}
	if c.waitAttempted {
		return ownedcommand.OwnershipError{Err: errors.New("original Git sole Wait attempt was not positively proved")}
	}
	stop := func() error {
		if ctx.Err() == nil {
			exited, e := c.observe()
			if e != nil {
				return e
			}
			if exited {
				return nil
			}
		}
		return c.retire()
	}
	waited, reaped := false, false
	var waitError error
	err := ownedcommand.WaitWithNotification(ctx, c.notification, c.observe, stop, func() error {
		c.drainFn() // No borrowed writer may still be called after the sole Wait.
		waited = true
		c.waitAttempted = true // Seal BEFORE releasing the original child to its sole Wait.
		if c.waitFn != nil {
			reaped, waitError = c.waitFn()
		} else {
			waitError = c.cmd.Wait()
			reaped = c.cmd.ProcessState != nil && !errors.Is(waitError, syscall.ECHILD)
		}
		if errors.Is(waitError, syscall.ECHILD) {
			reaped = false
		}
		return waitError
	})
	if !waited || !reaped {
		c.closeIOFn()
		c.drainFn() // Own pipe closure is not process/group signal authority.
		c.result = ownedcommand.OwnershipError{Err: errors.Join(err, errors.New("original Git child join remains unproved"))}
		if waited || errors.Is(err, syscall.ECHILD) {
			c.lost = c.result
		}
		return c.result
	}
	c.joined = true
	// Cmd.Wait historically prefers the actual exit status over watcher/pipe errors.
	if waitError != nil {
		c.result = waitError
	} else {
		c.result = err
	}
	return c.result
}

// complete never releases the calling stack while the original child remains
// unproved. Each bounded attempt keeps the same cmd/notification and capture;
// backoff has no canceled-context busy loop and emits one fixed diagnostic.
func complete(ctx context.Context, c *childLease, pause func(time.Duration), warn func()) error {
	err := c.finish(ctx)
	if c.joined {
		return err
	}
	original := err
	warn()
	retry, cancel := context.WithCancel(context.Background())
	cancel()
	delay := 20 * time.Millisecond
	for !c.joined {
		pause(delay)
		_ = c.finish(retry)
		delay = min(delay*2, time.Second)
	}
	return original
}

func prepare(cmd *exec.Cmd) error {
	if cmd == nil {
		return errors.New("gitrun requires an original command")
	}
	if cmd.Process != nil {
		return errors.New("exec: already started")
	}
	if cmd.Stdin != nil {
		return errors.New("gitrun simple hardened consumers require closed stdin")
	}
	if cmd.WaitDelay != 0 {
		return errors.New("gitrun does not change an existing WaitDelay policy")
	}
	if e := configureGroup(cmd); e != nil {
		return e
	}
	// The original CommandContext still checks pre-Start cancellation, but must
	// not install its independent watchCtx goroutine: this owner handles cancel.
	cmd.Cancel = nil
	return nil
}

type pipeCapture struct {
	reader, writer *os.File
	target         io.Writer
	err            error
}

// A nil descriptor remains os/exec's native devnull; a caller-owned file is
// passed through directly and never closed by this owner. Only ordinary capture
// writers need manual pipes whose copying must join before the sole Wait.
func captureTarget(target io.Writer) (io.Writer, *pipeCapture, error) {
	if target == nil {
		return nil, nil, nil
	}
	if file, ok := target.(*os.File); ok {
		return file, nil, nil
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	return writer, &pipeCapture{reader: reader, writer: writer, target: target}, nil
}

func sameWriter(a, b io.Writer) bool {
	return a != nil && b != nil && reflect.TypeOf(a).Comparable() && a == b
}

// Run preserves original argv/Dir/environment/hardening, uncapped output,
// original exit errors and parent deadline. Success never kills or requires
// quiescence of intentional background descendants.
func Run(ctx context.Context, cmd *exec.Cmd) error {
	if ctx == nil {
		return errors.New("gitrun requires a parent context")
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	if e := prepare(cmd); e != nil {
		return e
	}
	copies := []*pipeCapture{}
	var readers, writers []*os.File
	closeReaders := func() {
		for _, f := range readers {
			_ = f.Close()
		}
	}
	closeWriters := func() {
		for _, f := range writers {
			_ = f.Close()
		}
	}
	defer closeReaders()
	defer closeWriters()
	originalOut, originalErr := cmd.Stdout, cmd.Stderr
	defer func() { cmd.Stdout, cmd.Stderr = originalOut, originalErr }()
	pipe := func(target io.Writer) (io.Writer, error) {
		writer, capture, e := captureTarget(target)
		if e != nil {
			return nil, e
		}
		if capture != nil {
			readers = append(readers, capture.reader)
			writers = append(writers, capture.writer)
			copies = append(copies, capture)
		}
		return writer, nil
	}
	var e error
	cmd.Stdout, e = pipe(originalOut)
	if e != nil {
		return e
	}
	if sameWriter(originalOut, originalErr) {
		cmd.Stderr = cmd.Stdout
	} else {
		cmd.Stderr, e = pipe(originalErr)
		if e != nil {
			return e
		}
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = cmd.Start(); e != nil {
		return e
	}
	closeWriters()
	var wg sync.WaitGroup
	for _, copyState := range copies {
		wg.Add(1)
		go func(c *pipeCapture) { defer wg.Done(); defer c.reader.Close(); _, c.err = io.Copy(c.target, c.reader) }(copyState)
	}
	drained := make(chan struct{})
	go func() { wg.Wait(); close(drained) }()
	lease := &childLease{cmd: cmd, notification: ownedcommand.NewChildExitNotification(processidentity.PID(cmd.Process.Pid)), drainFn: func() { <-drained }, closeIOFn: closeReaders}
	// Match Cmd.Run's inherited-pipe behavior without releasing the leader's
	// identity while waiting for those pipes. Cancellation enters fenced retire.
	select {
	case <-drained:
	case <-ctx.Done():
	}
	e = complete(ctx, lease, time.Sleep, func() { slog.Warn("Git child cleanup remains unproved; retaining the original caller until joined") })
	if e != nil {
		return e
	}
	for _, c := range copies {
		if c.err != nil {
			return c.err
		}
	}
	return nil
}

// Output preserves Cmd.Output's stdout and original *exec.ExitError identity,
// including its existing32KiB-prefix/suffix stderr behavior; Run adds no cap.
func Output(ctx context.Context, cmd *exec.Cmd) ([]byte, error) {
	if cmd == nil {
		return nil, errors.New("gitrun requires an original command")
	}
	if cmd.Stdout != nil {
		return nil, errors.New("exec: Stdout already set")
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	captureErr := cmd.Stderr == nil
	var stderr outputStderr
	if captureErr {
		cmd.Stderr = &stderr
	}
	err := Run(ctx, cmd)
	if exit, ok := err.(*exec.ExitError); ok && captureErr {
		exit.Stderr = stderr.Bytes()
	}
	return out.Bytes(), err
}
