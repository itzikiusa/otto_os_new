package connectionruntime

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"time"

	"otto/internal/sshplan"
)

// StartError distinguishes failure before a child exists from wait failures.
type StartError struct{ Err error }

func (e *StartError) Error() string { return e.Err.Error() }
func (e *StartError) Unwrap() error { return e.Err }

type OSExecutor struct{}

// Run directly executes the planned program (never an implicit shell), inherits
// daemon PATH/environment with planned overrides, closes stdin after the payload,
// captures output, and always waits/reaps. Source probes do not use spec.Cwd.
func (OSExecutor) Run(ctx context.Context, s sshplan.CommandSpec, input []byte) (Output, error) {
	cmd := exec.CommandContext(ctx, s.Program, s.Args...)
	cmd.Env = os.Environ()
	for _, pair := range s.Env {
		cmd.Env = append(cmd.Env, pair[0]+"="+pair[1])
	}
	cmd.Stdin = bytes.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// Bound pipe drain after cancellation when a descendant retained a descriptor.
	// CommandContext kills the actual child; Wait then reaps it before returning.
	cmd.WaitDelay = 250 * time.Millisecond
	if e := cmd.Start(); e != nil {
		return Output{}, &StartError{Err: e}
	}
	e := cmd.Wait()
	out := Output{Stdout: stdout.Bytes(), Stderr: stderr.Bytes(), ExitCode: cmd.ProcessState.ExitCode()}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if e == nil {
		return out, nil
	}
	var exit *exec.ExitError
	if errors.As(e, &exit) {
		out.Signal = processSignal(cmd.ProcessState)
		return out, nil
	}
	return out, e
}
