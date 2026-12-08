//go:build darwin || linux

package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"os/exec"
	"otto/internal/transcript"
	"syscall"
	"time"
)

// RunCLIExec is the non-Claude source helper. Claude always uses the interactive
// Runner; this helper never substitutes print mode for the native PTY protocol.
func RunCLIExec(ctx context.Context, program string, args []string, prompt, cwd string, timeout time.Duration) (string, error) {
	return RunCLIExecWith(ctx, program, args, nil, prompt, cwd, timeout)
}
func RunCLIExecWith(ctx context.Context, program string, args []string, promptFlag *string, prompt, cwd string, timeout time.Duration) (string, error) {
	if e := ctx.Err(); e != nil {
		return "", e
	}
	childCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := prepareCLIExec(program, cliExecArguments(args, promptFlag, prompt), cwd)
	stdout, stderr, e := runOwnedCLIExec(childCtx, cmd)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if errors.Is(childCtx.Err(), context.DeadlineExceeded) {
		return "", upstream("'%s' timed out after %ds", program, int64(timeout/time.Second))
	}
	if e == nil {
		return transcript.LossyUTF8(stdout), nil
	}
	var exit *exec.ExitError
	if !errors.As(e, &exit) {
		return "", upstream("failed to spawn '%s': %s", program, e)
	}
	return "", cliExecFailure(program, exit, stderr)
}

func cliExecArguments(args []string, promptFlag *string, prompt string) []string {
	result := append([]string{}, args...)
	if promptFlag == nil {
		return append(result, "--", prompt)
	}
	return append(result, *promptFlag+"="+prompt)
}

type cliExecExitMetadata interface {
	ExitCode() int
	Sys() any
}

func cliExecStatus(exit cliExecExitMetadata) string {
	status := fmt.Sprintf("exit status: %d", exit.ExitCode())
	if wait, ok := exit.Sys().(syscall.WaitStatus); ok && wait.Signaled() {
		status = fmt.Sprintf("signal: %d (%s)", wait.Signal(), unix.SignalName(unix.Signal(wait.Signal())))
		if wait.CoreDump() {
			status += " (core dumped)"
		}
	}
	return status
}
func cliExecFailure(program string, exit cliExecExitMetadata, stderr []byte) error {
	status := cliExecStatus(exit)
	detail := []rune(transcript.LossyUTF8(stderr))
	if len(detail) > 200 {
		detail = detail[:200]
	}
	return upstream("'%s' exited with %s: %s", program, status, string(detail))
}
