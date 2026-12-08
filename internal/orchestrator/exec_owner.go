//go:build darwin || linux

package orchestrator

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"

	"otto/internal/ownedcommand"
	"otto/internal/processidentity"
)

func prepareCLIExec(program string, args []string, cwd string) *exec.Cmd {
	// Preserve the existing ambient executable/environment selection and raw cwd.
	// No CommandContext watchCtx may signal after its internal Process.Wait reaps.
	command := exec.Command(program, args...)
	command.Dir = cwd
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.WaitDelay = time.Second
	return command
}

type cliExecCapture struct {
	reader io.ReadCloser
	done   chan struct{}
	data   []byte
	err    error
}

func newCLIExecCapture(reader io.ReadCloser) *cliExecCapture {
	capture := &cliExecCapture{reader: reader, done: make(chan struct{})}
	go func() {
		defer close(capture.done)
		defer reader.Close()
		capture.data, capture.err = io.ReadAll(reader)
	}()
	return capture
}
func (c *cliExecCapture) ready() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

type cliExecDrains struct {
	stdout, stderr *cliExecCapture
	delay          time.Duration
	timer          *time.Timer
	timerDone      chan struct{}
	expired        atomic.Bool
}

func (p *cliExecDrains) startDeadline() {
	if p.timer != nil {
		return
	}
	p.timerDone = make(chan struct{})
	p.timer = time.AfterFunc(p.delay, func() {
		defer close(p.timerDone)
		if p.stdout.ready() && p.stderr.ready() {
			return
		}
		p.expired.Store(true)
		_ = p.stdout.reader.Close()
		_ = p.stderr.reader.Close()
	})
}
func (p *cliExecDrains) finishDeadline() {
	if p.timer == nil {
		return
	}
	if p.timer.Stop() {
		close(p.timerDone)
	}
	<-p.timerDone
}
func (p *cliExecDrains) joined() bool { return p.stdout.ready() && p.stderr.ready() }
func (p *cliExecDrains) failure() error {
	if p.expired.Load() {
		return exec.ErrWaitDelay
	}
	return errors.Join(p.stdout.err, p.stderr.err)
}

// Domain policy differs deliberately from the generic cleanup executor: a
// naturally completed command may leave successful background work whose stdio
// is closed. Only cancellation/timeout retires the original process group.
// Both paths reserve the original leader until copier/notifier joins and the
// final signal opportunity have ended, then perform exactly one Wait.
type cliExecOwner struct {
	notification *ownedcommand.ExitNotification
	observe      func() (bool, error)
	retire       func() error
	soleWait     func() (bool, error)
	drains       *cliExecDrains
	sealed       bool
	retired      bool
	waited       bool
	unprovedWait error
	lost         error
	retry        func()
}

func (o *cliExecOwner) stop(ctx context.Context) error {
	if o.sealed {
		return ownedcommand.OwnershipError{Err: errors.New("original CLI owner is sealed after sole Wait")}
	}
	exited, err := o.observe()
	if err != nil {
		return ownedcommand.OwnershipError{Err: err}
	}
	if !exited && ctx.Err() == nil {
		return ownedcommand.OwnershipError{Err: errors.New("original CLI exit notification remains unproved")}
	}
	o.drains.startDeadline()
	canceled := o.retired
	retire := func() error {
		if canceled {
			return nil
		}
		if err := o.retire(); err != nil {
			return err
		}
		canceled = true
		o.retired = true
		return nil
	}
	// The first signal is never delayed behind the inherited-pipe grace period.
	if ctx.Err() != nil {
		if err := retire(); err != nil {
			return err
		}
	}
	out, stderr := o.drains.stdout.done, o.drains.stderr.done
	for out != nil || stderr != nil {
		if ctx.Err() != nil && !canceled {
			if err := retire(); err != nil {
				return err
			}
		}
		if canceled {
			select {
			case <-out:
				out = nil
			case <-stderr:
				stderr = nil
			}
		} else {
			select {
			case <-out:
				out = nil
			case <-stderr:
				stderr = nil
			case <-ctx.Done():
				if err := retire(); err != nil {
					return err
				}
			}
		}
	}
	// Last cancellation observation before sealing the command. A later cancel
	// cannot signal a recycled group, nor kill already-completed background work.
	if ctx.Err() != nil && !canceled {
		if err := retire(); err != nil {
			return err
		}
	}
	return nil
}
func (o *cliExecOwner) attempt(ctx context.Context) error {
	if o.lost != nil {
		return ownedcommand.OwnershipError{Err: o.lost}
	}
	if o.sealed {
		failure := o.unprovedWait
		if failure == nil {
			failure = errors.New("original CLI owner already completed")
		}
		return ownedcommand.OwnershipError{Err: failure}
	}
	err := ownedcommand.WaitWithNotification(ctx, o.notification, o.observe, func() error { return o.stop(ctx) }, func() error { return o.waitAfterDrain(ctx) })
	if errors.Is(err, syscall.ECHILD) {
		o.lost = err
	}
	return err
}
func (o *cliExecOwner) waitAfterDrain(ctx context.Context) error {
	o.drains.finishDeadline()
	if ctx.Err() != nil && !o.retired {
		if err := o.retire(); err != nil {
			return ownedcommand.OwnershipError{Err: err}
		}
		o.retired = true
	}
	if !o.drains.joined() {
		return ownedcommand.OwnershipError{Err: errors.New("original CLI output copiers remain unjoined")}
	}
	// No signaling callback exists outside this controller. Seal before the
	// original Process.Wait can release the numeric PID/process-group authority.
	o.sealed = true
	o.waited = true
	proved, waitErr := o.soleWait()
	if !proved || errors.Is(waitErr, syscall.ECHILD) {
		o.unprovedWait = errors.Join(waitErr, errors.New("original CLI sole Wait proof unavailable"))
		return ownedcommand.OwnershipError{Err: o.unprovedWait}
	}
	if waitErr != nil {
		return waitErr
	}
	return o.drains.failure()
}
func (o *cliExecOwner) wait(ctx context.Context) error {
	for {
		err := o.attempt(ctx)
		var unproved interface{ UnprovedChildOwnership() }
		if !errors.As(err, &unproved) {
			return err
		}
		// The exported free function has no independent Close owner to hand off.
		// Keep this SAME call/controller/notifier/capture lease reachable until proof;
		// never return an unproved error and let a background goroutine be forgotten.
		if o.retry != nil {
			o.retry()
		} else {
			time.Sleep(100 * time.Millisecond)
		}
	}
}
func retireCLIExec(command *exec.Cmd, observe func() (bool, error)) error {
	quiet := func() (bool, error) {
		return processidentity.OwnedChildGroupQuiescent(processidentity.PID(command.Process.Pid))
	}
	if err := ownedcommand.StopObservedGroup(observe, quiet, func() error {
		return ownedcommand.Retire(func() error { _, err := observe(); return err }, func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGKILL) }, func() error {
			exited, err := observe()
			if err != nil {
				return ownedcommand.OwnershipError{Err: err}
			}
			if exited {
				return nil
			}
			return command.Process.Kill()
		})
	}); err != nil {
		return err
	}
	return ownedcommand.AwaitGroupQuiescent(observe, quiet, 5*time.Second)
}
func runOwnedCLIExec(ctx context.Context, command *exec.Cmd) ([]byte, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	// Fail unsupported observation before starting an otherwise unretainable child.
	if _, err := processidentity.NewInspector(); err != nil {
		return nil, nil, err
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	defer stdoutR.Close()
	defer stdoutW.Close()
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	defer stderrR.Close()
	defer stderrW.Close()
	command.Stdout = stdoutW
	command.Stderr = stderrW
	if err = ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err = command.Start(); err != nil {
		return nil, nil, err
	}
	_ = stdoutW.Close()
	_ = stderrW.Close()
	drains := &cliExecDrains{stdout: newCLIExecCapture(stdoutR), stderr: newCLIExecCapture(stderrR), delay: command.WaitDelay}
	observe := func() (bool, error) {
		return processidentity.ObserveChildUnreaped(processidentity.PID(command.Process.Pid))
	}
	owner := &cliExecOwner{notification: ownedcommand.NewChildExitNotification(processidentity.PID(command.Process.Pid)), observe: observe, drains: drains}
	owner.retire = func() error { return retireCLIExec(command, observe) }
	owner.soleWait = func() (bool, error) { err := command.Wait(); return command.ProcessState != nil, err }
	err = owner.wait(ctx)
	return drains.stdout.data, drains.stderr.data, err
}
