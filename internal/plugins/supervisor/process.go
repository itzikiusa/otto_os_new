package supervisor

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"otto/internal/ownedcommand"
	"otto/internal/processidentity"
	"otto/internal/sourceexec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ExecLauncher starts only the caller's explicit argv; no shell is inserted.
// Request cancellation during readiness is handled by Manager. A successfully
// published process survives the enable HTTP request's context and ends at Stop.
type ExecLauncher struct{}

func (ExecLauncher) Start(ctx context.Context, s Command) (Child, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd, err := prepareCommand(s)
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	life, cancel := context.WithCancel(context.Background())
	return &execChild{cmd: cmd, life: life, cancel: cancel, gate: make(chan struct{}, 1)}, nil
}

// prepareCommand does not launch a process. WaitDelay prevents inherited
// descendant pipes from pinning Wait after the direct child has exited.
func prepareCommand(s Command) (*exec.Cmd, error) {
	if len(s.Argv) == 0 {
		return nil, errors.New("plugin exec must not be empty")
	}
	program, err := sourceexec.ResolveProgram(s.Argv[0], s.Dir, s.Env)
	if err != nil {
		return nil, err
	}
	// A resolver candidate from relative child cwd is still relative to this
	// daemon. Anchor it before exec.Cmd changes directory, retaining raw symlink
	// and parent-component semantics. Explicit slash-containing argv stays child-relative.
	if !strings.ContainsRune(s.Argv[0], os.PathSeparator) && !filepath.IsAbs(program) {
		cwd, e := os.Getwd()
		if e != nil {
			return nil, e
		}
		program = cwd + string(os.PathSeparator) + program
	}
	cmd := exec.Command(program, s.Argv[1:]...)
	cmd.Args[0] = s.Argv[0]
	cmd.Dir = s.Dir
	cmd.Env = s.Env
	cmd.Stdout = s.Stdout
	cmd.Stderr = s.Stderr
	cmd.WaitDelay = time.Second
	if err := configurePluginGroup(cmd); err != nil {
		return nil, err
	}
	return cmd, nil
}

// execChild retains the original, unreaped group leader until group cleanup and
// cmd.Wait (including its pipe writers) have both completed. Kill requests that
// protocol; it deliberately does not claim that cleanup has joined.
type execChild struct {
	cmd          *exec.Cmd
	notification *ownedcommand.ExitNotification
	life         context.Context
	cancel       context.CancelFunc
	gate         chan struct{}
	joined       bool
	result       error
	observe      func() (bool, error)
	quiet        func() (bool, error)
	retire       func() error
	soleWait     func() error
}

func (c *execChild) Kill() error                      { c.cancel(); return nil }
func (c *execChild) Wait() error                      { return c.wait(context.Background(), false) }
func (c *execChild) Retire(ctx context.Context) error { c.cancel(); return c.wait(ctx, true) }
func (c *execChild) wait(ctx context.Context, cleanup bool) error {
	select {
	case c.gate <- struct{}{}:
	case <-ctx.Done():
		return ownedcommand.OwnershipError{Err: ctx.Err()}
	}
	defer func() { <-c.gate }()
	if c.joined {
		if cleanup {
			return nil
		}
		return c.result
	}
	observe := c.observe
	if observe == nil {
		observe = func() (bool, error) {
			return processidentity.ObserveChildUnreaped(processidentity.PID(c.cmd.Process.Pid))
		}
	}
	quiet := c.quiet
	if quiet == nil {
		quiet = func() (bool, error) {
			return processidentity.OwnedChildGroupQuiescent(processidentity.PID(c.cmd.Process.Pid))
		}
	}
	retire := c.retire
	if retire == nil {
		retire = func() error {
			return ownedcommand.Retire(func() error { _, e := observe(); return e }, func() error { return killPluginGroup(c.cmd) }, func() error {
				exited, e := observe()
				if e != nil {
					return e
				}
				if exited {
					return nil
				}
				return c.cmd.Process.Kill()
			})
		}
	}
	stop := func() error {
		if e := ownedcommand.StopObservedGroup(observe, quiet, retire); e != nil {
			return e
		}
		return ownedcommand.AwaitGroupQuiescent(observe, quiet, 5*time.Second)
	}
	soleWait := c.soleWait
	if soleWait == nil {
		soleWait = func() error {
			e := c.cmd.Wait()
			if c.cmd.ProcessState == nil || errors.Is(e, syscall.ECHILD) {
				return ownedcommand.OwnershipError{Err: errors.Join(errors.New("plugin sole Wait did not prove child reaped"), e)}
			}
			return e
		}
	}
	// Only this callback may release the original leader. Even an exit-status
	// error is joined; ownership failures must preserve the lease for retry.
	called := false
	if c.notification == nil && c.observe == nil && c.cmd != nil && c.cmd.Process != nil {
		c.notification = ownedcommand.NewChildExitNotification(processidentity.PID(c.cmd.Process.Pid))
	}
	e := ownedcommand.WaitWithNotification(c.life, c.notification, observe, stop, func() error { called = true; return soleWait() })
	if called && !unprovedOwnership(e) {
		c.joined = true
		c.result = e
		if cleanup {
			return nil
		}
		return e
	}
	if !unprovedOwnership(e) {
		e = ownedcommand.OwnershipError{Err: e}
	}
	return e
}

type tail struct {
	mu    sync.Mutex
	limit int
	data  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := len(p)
	if len(p) >= t.limit {
		t.data = append(t.data[:0], p[len(p)-t.limit:]...)
		return n, nil
	}
	excess := len(t.data) + len(p) - t.limit
	if excess > 0 {
		copy(t.data, t.data[excess:])
		t.data = t.data[:len(t.data)-excess]
	}
	t.data = append(t.data, p...)
	return n, nil
}
func (t *tail) String() string { t.mu.Lock(); defer t.mu.Unlock(); return string(t.data) }
func withSink(log io.Writer, sink io.Writer) io.Writer {
	if sink == nil {
		return log
	}
	return io.MultiWriter(log, sink)
}
