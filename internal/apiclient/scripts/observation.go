package scripts

import (
	"os"
	"os/exec"
	"time"
)

// Private observation only. No public constructor/job field or child wire/global
// is added. The callback must return promptly; its returned stop function must
// stop AND join all PID samplers/instrumentation before the owner may reap.
type runnerStarted struct {
	pid int
	at  time.Time
}
type runnerReaped struct {
	pid         int
	started, at time.Time
	state       *os.ProcessState
	err         error
}

// Stop/join before Wait retains the unreaped child's identity throughout every
// sample, even after it exits. Reaped observation receives actual post-Wait usage.
func observedWait(stop func(), wait func() error, reaped func(error)) error {
	if stop != nil {
		stop()
	}
	err := wait()
	if reaped != nil {
		reaped(err)
	}
	return err
}

// Called immediately after successful Start while Run alone owns the unreaped
// child. All Run paths use this returned sole Wait operation, including setup
// failure, cancellation, timeout and normal exit. Nil observers preserve the
// original direct Wait, with no timestamp/callback/sampler work in production.
func (runner *Runner) observeOwnedChild(command *exec.Cmd) func() error {
	started, reaped := runner.started, runner.reaped
	if started == nil && reaped == nil {
		return command.Wait
	}
	at := time.Now()
	pid := command.Process.Pid
	var stop func()
	if started != nil {
		stop = started(runnerStarted{pid: pid, at: at})
	}
	return func() error {
		return observedWait(stop, command.Wait, func(err error) {
			if reaped != nil {
				reaped(runnerReaped{pid: pid, started: at, at: time.Now(), state: command.ProcessState, err: err})
			}
		})
	}
}
