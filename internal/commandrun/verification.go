//go:build darwin || linux

package commandrun

import (
	"context"
	"errors"
	"fmt"
	"otto/internal/rustutf8"
	"time"
)

// CmdRun is the source verification result; failures remain data, not success.
type CmdRun struct {
	Success    bool   `json:"success"`
	ExitCode   int    `json:"exit_code"`
	Output     string `json:"output"`
	DurationMS uint64 `json:"duration_ms"`
}

func Verify(ctx context.Context, cwd, command string, seconds uint64) CmdRun {
	start := time.Now()
	if ctx.Err() != nil {
		return verificationResult(Output{}, ctx.Err(), seconds, start)
	}
	out, err := Run(ctx, Spec{Program: "sh", Args: []string{"-c", command}, Directory: cwd, TimeoutSeconds: &seconds, CleanupGroup: true})
	return verificationResult(out, err, seconds, start)
}
func verificationResult(out Output, err error, seconds uint64, start time.Time) CmdRun {
	result := CmdRun{Success: out.Success, ExitCode: -1, DurationMS: uint64(time.Since(start).Milliseconds())}
	if err != nil {
		result.Success = false
		var runErr *Error
		switch {
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			result.Output = "verification cancelled"
		case errors.As(err, &runErr) && runErr.Stage == Timeout:
			result.Output = fmt.Sprintf("verification timed out after %ds", seconds)
		case errors.As(err, &runErr) && runErr.Stage == Spawn:
			result.Output = "failed to spawn verification: " + runErr.Error()
		default:
			result.Output = "verification failed: " + err.Error()
		}
		return result
	}
	if out.Code != nil {
		result.ExitCode = *out.Code
	}
	result.Output = rustutf8.Lossy(out.Stdout)
	if len(out.Stderr) > 0 {
		result.Output += "\n--- stderr ---\n" + rustutf8.Lossy(out.Stderr)
	}
	return result
}
