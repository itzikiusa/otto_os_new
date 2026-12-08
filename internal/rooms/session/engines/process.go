package engines

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"
)

// runCapture owns exactly this child and joins all of its I/O and Wait before
// returning. Error text never includes child stderr or private evidence.
func runCapture(ctx context.Context, program string, args []string, input []byte, cwd string, timeout time.Duration) ([]byte, []byte, error) {
	if e := ctx.Err(); e != nil {
		return nil, nil, e
	}
	bounded, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.Command(program, args...)
	cmd.Dir = cwd
	cmd.Env = []string{}
	for _, key := range []string{"HOME", "PATH", "TMPDIR", "CODEX_HOME", "USER", "LANG"} {
		if v, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+v)
		}
	}
	stdinR, stdinW, e := os.Pipe()
	if e != nil {
		return nil, nil, upstream("Could not start local recognition/summary program: " + e.Error())
	}
	defer stdinR.Close()
	defer stdinW.Close()
	stdoutR, stdoutW, e := os.Pipe()
	if e != nil {
		return nil, nil, upstream("Could not start local recognition/summary program: " + e.Error())
	}
	defer stdoutR.Close()
	defer stdoutW.Close()
	stderrR, stderrW, e := os.Pipe()
	if e != nil {
		return nil, nil, upstream("Could not start local recognition/summary program: " + e.Error())
	}
	defer stderrR.Close()
	defer stderrW.Close()
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	if e = cmd.Start(); e != nil {
		return nil, nil, upstream("Could not start local recognition/summary program: " + e.Error())
	}
	stdinR.Close()
	stdoutW.Close()
	stderrW.Close()
	type result struct {
		kind int
		data []byte
		err  error
	}
	results := make(chan result, 4)
	go func() { b, e := readBounded(stdoutR); results <- result{kind: 0, data: b, err: e} }()
	go func() { b, e := readBounded(stderrR); results <- result{kind: 1, data: b, err: e} }()
	go func() {
		_, e := stdinW.Write(input)
		stdinW.Close()
		if e != nil {
			e = upstream("Could not provide summary input: " + e.Error())
		}
		results <- result{kind: 2, err: e}
	}()
	go func() { e := cmd.Wait(); results <- result{kind: 3, err: e} }()
	var out, errout []byte
	var failure, waitError error
	count := 0
	done := bounded.Done()
	abort := func() { _ = cmd.Process.Kill(); _ = stdinW.Close(); _ = stdoutR.Close(); _ = stderrR.Close() }
	for count < 4 {
		select {
		case r := <-results:
			count++
			switch r.kind {
			case 0:
				out = r.data
			case 1:
				errout = r.data
			case 3:
				waitError = r.err
			}
			if r.kind != 3 && r.err != nil && failure == nil {
				failure = r.err
				abort()
			}
		case <-done:
			if failure == nil {
				if ctx.Err() != nil {
					failure = ctx.Err()
				} else {
					failure = upstream("Local recognition/summary timed out; the transcript remains saved")
				}
			}
			abort()
			done = nil
		}
	}
	if failure != nil {
		return nil, nil, failure
	}
	if waitError != nil {
		if _, ok := waitError.(*exec.ExitError); ok {
			return nil, nil, upstream(fmt.Sprintf("Local recognition/summary process failed (%s); check installation, model and Codex sign-in", sourceProcessStatus(cmd.ProcessState.ExitCode(), cmd.ProcessState.String())))
		}
		return nil, nil, upstream("Local process wait failed: " + waitError.Error())
	}
	return out, errout, nil
}
func run(ctx context.Context, program string, args []string, input []byte, cwd string, timeout time.Duration) ([]byte, error) {
	out, _, e := runCapture(ctx, program, args, input, cwd, timeout)
	return out, e
}

// Rust's numeric ExitStatus display includes a colon. Preserve platform text
// for non-numeric termination; signal/core-dump wording is not normalized here.
func sourceProcessStatus(code int, fallback string) string {
	if code >= 0 {
		return fmt.Sprintf("exit status: %d", code)
	}
	return fallback
}
