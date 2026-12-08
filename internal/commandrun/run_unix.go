//go:build darwin || linux

// Package commandrun owns the shared bounded, draining verification/scheduled child.
package commandrun

import (
	"context"
	"fmt"
	"io"
	"math"
	"os/exec"
	"otto/internal/pty"
	"syscall"
	"time"
)

type Stage string

const (
	Spawn     Stage = "spawn"
	Timeout   Stage = "timeout"
	Execution Stage = "execution"
)

type Error struct {
	Stage Stage
	Cause error
}

func (e *Error) Error() string {
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return string(e.Stage)
}
func (e *Error) Unwrap() error { return e.Cause }

const StreamBytes = 512 * 1024

type PipeOutput struct {
	Bytes []byte
	Err   error
}

func Drain(stream io.Reader) PipeOutput {
	kept := make([]byte, 0, 8192)
	omitted := uint64(0)
	chunk := make([]byte, 8192)
	for {
		n, e := stream.Read(chunk)
		take := min(n, StreamBytes-len(kept))
		kept = append(kept, chunk[:take]...)
		extra := uint64(n - take)
		if math.MaxUint64-omitted < extra {
			omitted = math.MaxUint64
		} else {
			omitted += extra
		}
		if e != nil {
			if e != io.EOF {
				return PipeOutput{Err: e}
			}
			break
		}
	}
	if omitted > 0 {
		kept = append(kept, fmt.Sprintf("\n[%d bytes omitted]\n", omitted)...)
	}
	return PipeOutput{Bytes: kept}
}

type Output struct {
	Code           *int
	Success        bool
	Stdout, Stderr []byte
}
type Spec struct {
	Program     string
	Args        []string
	Directory   string
	Environment []string
	Timeout     time.Duration
	// TimeoutSeconds preserves the source u64 verification interval when set.
	TimeoutSeconds *uint64
	CleanupGroup   bool
}

func Run(ctx context.Context, spec Spec) (Output, error) {
	timeout := spec.Timeout
	if e := pty.RequireChildObserver(); e != nil {
		return Output{}, e
	}
	if e := ctx.Err(); e != nil {
		return Output{}, e
	}
	cmd := exec.Command(spec.Program, spec.Args...)
	cmd.Dir = spec.Directory
	cmd.Env = spec.Environment
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		return Output{}, &Error{Stage: Spawn, Cause: e}
	}
	stderr, e := cmd.StderrPipe()
	if e != nil {
		return Output{}, &Error{Stage: Spawn, Cause: e}
	}
	if e = cmd.Start(); e != nil {
		return Output{}, &Error{Stage: Spawn, Cause: e}
	}
	// The sole Wait occurs AFTER all possible killpg calls. Existing waitid
	// WNOWAIT keeps this owned leader's PID reserved, including after exit.
	observed := make(chan error, 1)
	go func() { observed <- pty.ObserveChildExitUnreaped(cmd.Process.Pid) }()
	outC, errC := make(chan PipeOutput, 1), make(chan PipeOutput, 1)
	go func() { outC <- Drain(stdout) }()
	go func() { errC <- Drain(stderr) }()
	var remaining uint64
	if spec.TimeoutSeconds != nil {
		timeout, remaining = secondsChunk(*spec.TimeoutSeconds)
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var out, errOut PipeOutput
	haveOut, haveErr, haveExit := false, false, false
	var failure error
	timedOut := false
	for !(haveOut && haveErr && haveExit) {
		select {
		case out = <-outC:
			haveOut = true
			outC = nil
			if out.Err != nil {
				failure = out.Err
			}
		case errOut = <-errC:
			haveErr = true
			errC = nil
			if errOut.Err != nil {
				failure = errOut.Err
			}
		case e = <-observed:
			haveExit = true
			observed = nil
			if e != nil {
				failure = e
			}
		case <-ctx.Done():
			failure = ctx.Err()
		case <-timer.C:
			if remaining > 0 {
				var next time.Duration
				next, remaining = secondsChunk(remaining)
				timer.Reset(next)
				continue
			}
			timedOut = true
			failure = &Error{Stage: Timeout}
		}
		if failure != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			break
		}
	}
	if !haveExit {
		<-observed
	}
	if !haveOut {
		out = <-outC
	}
	if !haveErr {
		errOut = <-errC
	}
	if spec.CleanupGroup {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	waitErr := cmd.Wait()
	if failure != nil {
		if ctx.Err() != nil {
			return Output{}, ctx.Err()
		}
		if timedOut {
			return Output{}, failure
		}
		return Output{}, &Error{Stage: Execution, Cause: failure}
	}
	code := cmd.ProcessState.ExitCode()
	var exitCode *int
	if code >= 0 {
		exitCode = &code
	}
	if waitErr != nil {
		if _, ok := waitErr.(*exec.ExitError); !ok {
			return Output{}, &Error{Stage: Execution, Cause: waitErr}
		}
	}
	return Output{Code: exitCode, Success: cmd.ProcessState.Success(), Stdout: out.Bytes, Stderr: errOut.Bytes}, nil
}

// Park in representable chunks; unlike saturation this preserves the full u64
// interval without wraparound or imposing an earlier verification deadline.
func secondsChunk(seconds uint64) (time.Duration, uint64) {
	const maxSeconds = uint64(math.MaxInt64 / int64(time.Second))
	chunk := min(seconds, maxSeconds)
	return time.Duration(chunk) * time.Second, seconds - chunk
}
