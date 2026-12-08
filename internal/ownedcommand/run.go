package ownedcommand

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"otto/internal/gitcmd"
	"otto/internal/processidentity"
	"otto/internal/sourceexec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

type Command struct {
	Program      string
	Argv0        string
	Args         []string
	Dir          string
	Timeout      time.Duration
	WaitDelay    time.Duration
	HardenGit    bool
	IgnoreStderr bool
	IgnoreStdout bool
	Stderr       io.Writer
	Consume      func(*os.File, *os.File) ([]byte, []byte, error)
}
type Output struct {
	Stdout, Stderr []byte
	ExitCode       int
	Status         string
	ProcessState   *os.ProcessState
}
type OperationError struct {
	Stage string
	Err   error
}

func (e OperationError) Error() string { return e.Err.Error() }
func (e OperationError) Unwrap() error { return e.Err }

type ExecutorOptions struct {
	Environment []string
	TempDir     string
}

// Executor retains every original child and private output capture until the
// sole-Wait protocol proves it joined. An unproved child is not forgotten just
// because its caller has returned an error; Close retries the retained leases.
type Executor struct {
	o            ExecutorOptions
	life         context.Context
	cancel       context.CancelFunc
	mu           sync.Mutex
	closed       bool
	unproved     bool
	running      sync.WaitGroup
	leases       map[*capture]struct{}
	streams      map[*Stream]struct{}
	closeOnce    sync.Once
	closeAttempt *executorCloseAttempt
	done         chan struct{}
}
type capture struct {
	mu             sync.Mutex
	cmd            *exec.Cmd
	stdout, stderr *os.File
	joined         bool
	cleanupOnce    sync.Once
	stream         *Stream
	failed         bool // guarded by Executor.mu
	notification   *ExitNotification
	observeFn      func() (bool, error)
	stopFn         func() error
	waitFn         func() (bool, error)
}

func NewExecutor(parent context.Context, o ExecutorOptions) (*Executor, error) {
	if parent == nil || o.Environment == nil || !filepath.IsAbs(o.TempDir) {
		return nil, errors.New("owned executor requires captured environment, absolute private scratch and lifetime")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if _, err := processidentity.NewInspector(); err != nil {
		return nil, err
	}
	o.Environment = append([]string{}, o.Environment...)
	life, cancel := context.WithCancel(parent)
	return &Executor{o: o, life: life, cancel: cancel, leases: map[*capture]struct{}{}, streams: map[*Stream]struct{}{}, done: make(chan struct{})}, nil
}
func (c *capture) observe() (bool, error) {
	if c.observeFn != nil {
		return c.observeFn()
	}
	return processidentity.ObserveChildUnreaped(processidentity.PID(c.cmd.Process.Pid))
}
func (c *capture) stop() error {
	if c.stopFn != nil {
		return c.stopFn()
	}
	quiet := func() (bool, error) {
		return processidentity.OwnedChildGroupQuiescent(processidentity.PID(c.cmd.Process.Pid))
	}
	if err := StopObservedGroup(c.observe, quiet, func() error {
		return Retire(func() error { _, err := c.observe(); return err }, func() error { return killGroup(c.cmd) }, func() error {
			exited, err := c.observe()
			if err != nil {
				return OwnershipError{err}
			}
			if exited {
				return nil
			}
			return c.cmd.Process.Kill()
		})
	}); err != nil {
		return err
	}
	return AwaitGroupQuiescent(c.observe, quiet, 5*time.Second)
}
func (c *capture) join(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.joined {
		return nil
	}
	waited, reaped := false, false
	if c.notification == nil && c.observeFn == nil && c.cmd != nil && c.cmd.Process != nil {
		c.notification = NewChildExitNotification(processidentity.PID(c.cmd.Process.Pid))
	}
	err := WaitWithNotification(ctx, c.notification, c.observe, c.stop, func() error {
		waited = true
		if c.waitFn != nil {
			var err error
			reaped, err = c.waitFn()
			return err
		}
		err := c.cmd.Wait()
		reaped = c.cmd.ProcessState != nil
		return err
	})
	if waited && reaped && !errors.Is(err, syscall.ECHILD) {
		c.joined = true
	}
	if waited && !c.joined {
		if err == nil {
			err = errors.New("Wait returned no original child exit state")
		}
		return OwnershipError{err}
	}
	return err
}
func (c *capture) isJoined() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.joined }
func (c *capture) cleanup() {
	c.cleanupOnce.Do(func() {
		for _, f := range []*os.File{c.stdout, c.stderr} {
			if f == nil {
				continue
			}
			original, err := f.Stat()
			if err == nil {
				current, e := os.Lstat(f.Name())
				if e == nil && os.SameFile(original, current) && current.Mode().IsRegular() {
					_ = os.Remove(f.Name())
				}
			}
			_ = f.Close()
		}
	})
}
func (e *Executor) Run(ctx context.Context, c Command) (Output, error) {
	if ctx == nil || c.Program == "" || c.Timeout < 0 || c.WaitDelay < 0 {
		return Output{}, errors.New("owned command requires request, literal program and nonnegative deadline")
	}
	e.mu.Lock()
	if e.closed || e.life.Err() != nil {
		e.mu.Unlock()
		return Output{}, errors.New("owned executor is closed")
	}
	if e.unproved {
		e.mu.Unlock()
		return Output{}, OwnershipError{errors.New("a retained child lease remains unproved")}
	}
	e.running.Add(1)
	e.mu.Unlock()
	defer e.running.Done()
	var cancel context.CancelFunc
	if c.Timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
	} else {
		ctx, cancel = context.WithCancel(ctx)
	}
	defer cancel()
	callback := make(chan struct{})
	stop := context.AfterFunc(e.life, func() { defer close(callback); cancel() })
	defer func() {
		if !stop() {
			<-callback
		}
	}()
	if err := ctx.Err(); err != nil {
		return Output{}, err
	}
	stdout, err := os.CreateTemp(e.o.TempDir, "otto-command-stdout-")
	if err != nil {
		return Output{}, OperationError{"capture", err}
	}
	stderr, err := os.CreateTemp(e.o.TempDir, "otto-command-stderr-")
	if err != nil {
		stdout.Close()
		os.Remove(stdout.Name())
		return Output{}, OperationError{"capture", err}
	}
	lease := &capture{stdout: stdout, stderr: stderr}
	retained := false
	defer func() {
		if !retained {
			lease.cleanup()
		}
	}()
	resolved, err := sourceexec.ResolveProgram(c.Program, c.Dir, e.o.Environment)
	if err != nil {
		return Output{}, OperationError{"spawn", err}
	}
	cmd := exec.Command(resolved, c.Args...)
	configureCommandIO(cmd, c, stdout, stderr, e.o.Environment)
	if c.HardenGit {
		gitcmd.Harden(cmd)
	}
	if err = configureChild(cmd); err != nil {
		return Output{}, OperationError{"spawn", err}
	}
	if err = ctx.Err(); err != nil {
		return Output{}, err
	}
	if err = cmd.Start(); err != nil {
		return Output{}, OperationError{"spawn", err}
	}
	lease.cmd = cmd
	e.mu.Lock()
	e.leases[lease] = struct{}{}
	e.mu.Unlock()
	err = lease.join(ctx)
	if !lease.isJoined() {
		retained = true
		e.mu.Lock()
		e.unproved = true
		lease.failed = true
		e.mu.Unlock()
		return Output{}, err
	}
	e.mu.Lock()
	delete(e.leases, lease)
	e.mu.Unlock()
	if ctx.Err() != nil {
		return Output{}, ctx.Err()
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return Output{}, OperationError{"wait", err}
	}
	out := Output{ExitCode: cmd.ProcessState.ExitCode(), Status: cmd.ProcessState.String(), ProcessState: cmd.ProcessState}
	if c.Consume != nil {
		out.Stdout, out.Stderr, err = c.Consume(stdout, stderr)
	} else {
		_, err = stdout.Seek(0, 0)
		if err == nil {
			out.Stdout, err = io.ReadAll(stdout)
		}
		if err == nil {
			_, err = stderr.Seek(0, 0)
		}
		if err == nil {
			out.Stderr, err = io.ReadAll(stderr)
		}
	}
	if err != nil {
		return out, OperationError{"read", err}
	}
	return out, nil
}

type executorCloseAttempt struct {
	done chan struct{}
	err  error
}

// Close fences new work immediately. A single retained worker joins admitted
// commands/streams and retries original leases; a caller's deadline only stops
// waiting, never abandons that worker or authorizes capture/borrower release.
func (e *Executor) Close(ctx context.Context) error {
	if ctx == nil {
		return errors.New("owned executor close requires a waiter context")
	}
	e.mu.Lock()
	e.closed = true
	e.cancel()
	e.closeOnce.Do(func() { go func() { e.running.Wait(); close(e.done) }() })
	attempt := e.closeAttempt
	if attempt != nil {
		select {
		case <-attempt.done:
			if attempt.err == nil {
				e.mu.Unlock()
				return nil
			}
			attempt = nil
		default:
		}
	}
	if attempt == nil {
		attempt = &executorCloseAttempt{done: make(chan struct{})}
		e.closeAttempt = attempt
		go e.retire(attempt)
	}
	e.mu.Unlock()
	select {
	case <-ctx.Done():
		e.mu.Lock()
		select {
		case <-attempt.done:
			result := attempt.err
			e.mu.Unlock()
			return result
		default:
			e.mu.Unlock()
			return OwnershipError{ctx.Err()}
		}
	case <-attempt.done:
		return attempt.err
	}
}
func (e *Executor) retire(attempt *executorCloseAttempt) {
	<-e.done
	e.mu.Lock()
	streams := make([]*Stream, 0, len(e.streams))
	for stream := range e.streams {
		streams = append(streams, stream)
	}
	e.mu.Unlock()
	var failure error
	for _, stream := range streams {
		failure = errors.Join(failure, stream.Close(context.Background()))
	}
	e.mu.Lock()
	pending := make([]*capture, 0, len(e.leases))
	for capture := range e.leases {
		if capture.stream == nil {
			pending = append(pending, capture)
		}
	}
	e.mu.Unlock()
	for _, capture := range pending {
		// The executor's canceled lifetime requests retirement immediately. A fresh
		// waiter context must not accidentally wait for an unproved live child to
		// exit naturally instead of retrying its original owned cleanup authority.
		err := capture.join(e.life)
		if !capture.isJoined() {
			failure = errors.Join(failure, err)
			continue
		}
		capture.cleanup()
		e.mu.Lock()
		delete(e.leases, capture)
		e.mu.Unlock()
	}
	e.mu.Lock()
	attempt.err = failure
	close(attempt.done)
	e.mu.Unlock()
}

// The default capture contract is unchanged. Explicit users can discard stdout
// and retain a bounded diagnostic writer; sole cmd.Wait still joins its copier.
func configureCommandIO(cmd *exec.Cmd, c Command, stdout, stderr *os.File, environment []string) {
	cmd.Args[0] = c.Program
	if c.Argv0 != "" {
		cmd.Args[0] = c.Argv0
	}
	cmd.Dir = c.Dir
	cmd.WaitDelay = c.WaitDelay
	cmd.Env = append([]string{}, environment...)
	if !c.IgnoreStdout {
		cmd.Stdout = stdout
	}
	if c.Stderr != nil {
		cmd.Stderr = c.Stderr
	} else if !c.IgnoreStderr {
		cmd.Stderr = stderr
	}
	cmd.Stdin = nil
}
