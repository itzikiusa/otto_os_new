package gitservice

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"otto/internal/ownedcommand"
	"otto/internal/processidentity"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Output consumers only submit requests. Only the retained, unreaped original
// child controller may deliver a signal, and it fences every delivery anew.
type gitStopControl struct {
	ctx       context.Context
	cancel    context.CancelFunc
	force     atomic.Bool
	forceOnce sync.Once
	forceDone chan struct{}
}

func newGitStopControl(parent context.Context) *gitStopControl {
	ctx, cancel := context.WithCancel(parent)
	return &gitStopControl{ctx: ctx, cancel: cancel, forceDone: make(chan struct{})}
}
func (s *gitStopControl) request() {
	s.force.Store(true)
	s.forceOnce.Do(func() { close(s.forceDone) })
	s.cancel()
}

// Separate IO consumers let normal successful background hooks keep running:
// join/fence consumers under the source WaitDelay BEFORE sole Wait, without
// mistaking a normal redirected background child for cancellation cleanup.
type gitPipeDrain struct {
	stdout, stderr        io.ReadCloser
	stdin                 io.WriteCloser
	prepared              []io.Closer
	feed                  io.Reader
	out, errOut           io.Writer
	done                  chan struct{}
	inErr, outErr, errErr error
	closeOnce             sync.Once
	delayErr              error
}

func (p *gitPipeDrain) close() {
	p.closeOnce.Do(func() {
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		if p.stdout != nil {
			_ = p.stdout.Close()
		}
		if p.stderr != nil {
			_ = p.stderr.Close()
		}
		for _, f := range p.prepared {
			_ = f.Close()
		}
	})
}
func (p *gitPipeDrain) join(ctx context.Context, delay time.Duration) error {
	select {
	case <-p.done:
		return errors.Join(p.delayErr, p.inErr, p.outErr, p.errErr)
	default:
	}
	if delay == 0 {
		select {
		case <-p.done:
			return errors.Join(p.delayErr, p.inErr, p.outErr, p.errErr)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-p.done:
		return errors.Join(p.delayErr, p.inErr, p.outErr, p.errErr)
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		p.delayErr = exec.ErrWaitDelay
		p.close()
		<-p.done
		return p.delayErr
	}
}

// Functions are explicit so pure controls can verify ordering and retention
// without launching a process. The live callbacks capture only the original Cmd.
type gitCommandOwner struct {
	control                                             *gitStopControl
	notification                                        *ownedcommand.ExitNotification
	observe                                             func() (bool, error)
	quiet                                               func() (bool, error)
	term, group, direct                                 func() error
	wait                                                func() (bool, error)
	immediate                                           func() bool
	drain                                               func(context.Context) error
	fence                                               func()
	grace                                               func(time.Duration)
	retry                                               func()
	report                                              func(error)
	termSent, graceDone, natural, joined, waitAttempted bool
	authorityLost                                       bool
	ioErr                                               error
	nativeErr                                           error
}

func (o *gitCommandOwner) probe() error {
	if o.authorityLost {
		return ownedcommand.OwnershipError{Err: errors.New("original Git native authority permanently lost")}
	}
	_, err := o.observe()
	return err
}
func signalAbsentOK(signal func() error) error {
	err := signal()
	if errors.Is(err, syscall.ESRCH) || errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}
func (o *gitCommandOwner) stop() error {
	if err := o.probe(); err != nil {
		return ownedcommand.OwnershipError{Err: err}
	}
	if o.natural {
		return nil
	}
	if o.control.ctx.Err() == nil {
		o.ioErr = o.drain(o.control.ctx)
		o.fence()
		if o.control.ctx.Err() == nil {
			// All consumers/callbacks are fenced. No future signal is possible.
			// Successful detached hook work retains the source normal semantics.
			o.natural = true
			return nil
		}
	}
	if err := ownedcommand.StopObservedGroup(o.observe, o.quiet, func() error {
		if !o.immediate() {
			if !o.termSent {
				if err := ownedcommand.Signal(o.probe, func() error { return signalAbsentOK(o.term) }); err != nil {
					return err
				}
				o.termSent = true
			}
			if !o.graceDone {
				o.grace(2 * time.Second)
				o.graceDone = true
			}
			if exited, err := o.observe(); err != nil {
				return ownedcommand.OwnershipError{Err: err}
			} else if exited {
				if quiet, err := o.quiet(); err != nil {
					return ownedcommand.OwnershipError{Err: err}
				} else if quiet {
					return nil
				}
			}
		}
		return ownedcommand.Retire(o.probe, func() error { return signalAbsentOK(o.group) }, func() error {
			exited, err := o.observe()
			if err != nil {
				return err
			}
			if exited {
				return nil
			}
			return signalAbsentOK(o.direct)
		})
	}); err != nil {
		return err
	}
	if err := ownedcommand.AwaitGroupQuiescent(o.observe, o.quiet, 5*time.Second); err != nil {
		return err
	}
	o.ioErr = o.drain(context.Background())
	o.fence()
	return nil
}
func (o *gitCommandOwner) run() error {
	reported := false
	for {
		if o.authorityLost {
			// ECHILD or a failed sole Wait permanently ends this lease's
			// native authority. A later same numeric PID cannot restore it.
			// Keep the original stack/captures, but never probe/signal/reap again.
			o.retry()
			continue
		}
		err := ownedcommand.WaitWithNotification(o.control.ctx, o.notification, o.observe, o.stop, func() error {
			if o.authorityLost || o.waitAttempted {
				return ownedcommand.OwnershipError{Err: errors.New("sole Git Wait returned no original exit proof")}
			}
			o.waitAttempted = true
			joined, err := o.wait()
			o.nativeErr = err
			o.joined = joined && !errors.Is(err, syscall.ECHILD)
			if !o.joined && err == nil {
				err = ownedcommand.OwnershipError{Err: errors.New("sole Git Wait returned no original exit proof")}
			}
			if err == nil {
				err = o.ioErr
			}
			return err
		})
		if o.joined {
			return err
		}
		if errors.Is(err, syscall.ECHILD) || o.waitAttempted {
			o.authorityLost = true
		}
		// Keep the original Cmd, notification, IO and commands lease; no caller
		// return, signal by reconstructed PID, second Wait or replacement owner.
		if !reported {
			o.report(err)
			reported = true
		}
		o.retry()
	}
}

// nil and *os.File are direct os/exec descriptor semantics. They MUST NOT
// acquire a pipe/consumer/WaitDelay because a normal background hook can inherit
// the original null or file descriptor without holding any parent callback.
func prepareGitPipes(cmd *exec.Cmd) (_ *gitPipeDrain, err error) {
	p := &gitPipeDrain{done: make(chan struct{})}
	defer func() {
		if err != nil {
			p.close()
		}
	}()
	if cmd.Stdin != nil {
		if _, direct := cmd.Stdin.(*os.File); !direct {
			p.feed = cmd.Stdin
			cmd.Stdin = nil
			p.stdin, err = cmd.StdinPipe()
			if err != nil {
				return nil, err
			}
			if child, ok := cmd.Stdin.(*os.File); ok {
				p.prepared = append(p.prepared, child)
			}
		}
	}
	if cmd.Stdout != nil {
		if _, direct := cmd.Stdout.(*os.File); !direct {
			p.out = cmd.Stdout
			cmd.Stdout = nil
			p.stdout, err = cmd.StdoutPipe()
			if err != nil {
				return nil, err
			}
			if child, ok := cmd.Stdout.(*os.File); ok {
				p.prepared = append(p.prepared, child)
			}
		}
	}
	if cmd.Stderr != nil {
		if _, direct := cmd.Stderr.(*os.File); !direct {
			p.errOut = cmd.Stderr
			cmd.Stderr = nil
			p.stderr, err = cmd.StderrPipe()
			if err != nil {
				return nil, err
			}
			if child, ok := cmd.Stderr.(*os.File); ok {
				p.prepared = append(p.prepared, child)
			}
		}
	}
	return p, nil
}
func (p *gitPipeDrain) start() {
	if p.stdin == nil && p.stdout == nil && p.stderr == nil {
		close(p.done)
		return
	}
	inDone, outDone, errDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	if p.stdin == nil {
		close(inDone)
	} else {
		go func() {
			defer close(inDone)
			_, p.inErr = io.Copy(p.stdin, p.feed)
			if errors.Is(p.inErr, syscall.EPIPE) {
				p.inErr = nil
			}
			_ = p.stdin.Close()
		}()
	}
	if p.stdout == nil {
		close(outDone)
	} else {
		go func() { defer close(outDone); _, p.outErr = io.Copy(p.out, p.stdout) }()
	}
	if p.stderr == nil {
		close(errDone)
	} else {
		go func() { defer close(errDone); _, p.errErr = io.Copy(p.errOut, p.stderr) }()
	}
	go func() { <-inDone; <-outDone; <-errDone; close(p.done) }()
}

func runGitOwned(cmd *exec.Cmd, control *gitStopControl, immediate func() bool, fence func(), started ...func()) error {
	if err := control.ctx.Err(); err != nil {
		return err
	}
	pipes, err := prepareGitPipes(cmd)
	if err != nil {
		return err
	}
	defer pipes.close()
	if err = startGitCommand(cmd, control); err != nil {
		return err
	}
	pipes.start()
	owner := originalGitOwner(cmd, control, immediate, func(ctx context.Context) error { return pipes.join(ctx, cmd.WaitDelay) }, fence)
	for _, callback := range started {
		callback()
	}
	err = owner.run()
	if owner.nativeErr != nil {
		return owner.nativeErr
	}
	return err
}

// Shared constructor for captured and interactive original children. Callers
// retain their own IO borrowers until drain/fence completes before sole Wait.
func originalGitOwner(cmd *exec.Cmd, control *gitStopControl, immediate func() bool, drain func(context.Context) error, fence func()) *gitCommandOwner {
	pid := processidentity.PID(cmd.Process.Pid) // retained original child only
	notification := ownedcommand.NewChildExitNotification(pid)
	return &gitCommandOwner{
		control: control, notification: notification,
		observe: func() (bool, error) { return processidentity.ObserveChildUnreaped(pid) },
		quiet:   func() (bool, error) { return processidentity.OwnedChildGroupQuiescent(pid) },
		term:    func() error { return terminateProcessGroup(cmd) },
		group:   func() error { return killProcessGroup(cmd) }, direct: cmd.Process.Kill,
		wait:      func() (bool, error) { err := cmd.Wait(); return cmd.ProcessState != nil, err },
		immediate: immediate, drain: drain, fence: fence,
		grace: func(delay time.Duration) {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			var exited <-chan struct{}
			if notification != nil {
				exited = notification.Done()
			}
			select {
			case <-timer.C:
			case <-control.forceDone:
			case <-exited:
			}
		},
		retry:  func() { time.Sleep(100 * time.Millisecond) },
		report: func(err error) { log.Printf("Git child ownership unproved; retaining original cleanup: %v", err) },
	}
}

// Shared launch boundary: no context watcher or signaling callback is installed
// in os/exec. Every successfully launched child enters originalGitOwner.
func startGitCommand(cmd *exec.Cmd, control *gitStopControl) error {
	if err := control.ctx.Err(); err != nil {
		return err
	}
	if _, err := processidentity.NewInspector(); err != nil {
		return err
	}
	configureProcessGroup(cmd)
	return cmd.Start()
}

// Interactive Git protocols keep their original IO borrower until it explicitly
// releases. Cancellation may retire the child, but never reaps under a borrower.
type gitProtocolBorrower struct {
	control     *gitStopControl
	input       io.WriteCloser
	output      io.ReadCloser
	released    chan struct{}
	finished    chan error
	releaseOnce sync.Once
}

func startGitBorrowed(cmd *exec.Cmd, control *gitStopControl, input io.WriteCloser, output io.ReadCloser) (*gitProtocolBorrower, error) {
	if err := startGitCommand(cmd, control); err != nil {
		return nil, err
	}
	b := &gitProtocolBorrower{control: control, input: input, output: output, released: make(chan struct{}), finished: make(chan error, 1)}
	drain := func(ctx context.Context) error {
		timer := time.NewTimer(cmd.WaitDelay)
		defer timer.Stop()
		select {
		case <-b.released:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			// Interrupt the original borrower, then JOIN it before sole Wait.
			_ = input.Close()
			_ = output.Close()
			<-b.released
			return exec.ErrWaitDelay
		}
	}
	owner := originalGitOwner(cmd, control, func() bool { return true }, drain, func() {})
	go func() {
		err := owner.run()
		if owner.nativeErr != nil {
			err = owner.nativeErr
		}
		b.finished <- err
	}()
	return b, nil
}
func (b *gitProtocolBorrower) join(abandon bool) error {
	b.releaseOnce.Do(func() { _ = b.input.Close(); close(b.released) })
	if abandon {
		b.control.request()
	}
	err := <-b.finished // retained same owner/controller until positive join
	_ = b.output.Close()
	return err
}
