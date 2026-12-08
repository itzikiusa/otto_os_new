//go:build darwin || linux

package automation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"otto/internal/commandrun"
	"otto/internal/rustutf8"
	"otto/internal/sandbox"
	"path/filepath"
	"strings"
	"time"
)

const streamBytes = commandrun.StreamBytes

type pipeOutput struct {
	bytes []byte
	err   error
}

func drain(r io.Reader) pipeOutput { o := commandrun.Drain(r); return pipeOutput{o.Bytes, o.Err} }

type shellOutput = commandrun.Output
type shellArgv struct {
	Program string
	Args    []string
}

func runShellOnce(ctx context.Context, command, cwd string, timeout time.Duration, confine *shellArgv) (shellOutput, error) {
	spec := commandrun.Spec{Program: "/bin/sh", Args: []string{"-c", command}, Directory: cwd, Timeout: timeout}
	if confine != nil {
		spec.Program, spec.Args = confine.Program, confine.Args
		spec.Environment = []string{}
		for _, key := range []string{"PATH", "HOME", "USER", "LOGNAME", "SHELL", "LANG", "TMPDIR", "TERM"} {
			if v, ok := os.LookupEnv(key); ok {
				spec.Environment = append(spec.Environment, key+"="+v)
			}
		}
	}
	out, e := commandrun.Run(ctx, spec)
	var runErr *commandrun.Error
	if errors.As(e, &runErr) {
		switch runErr.Stage {
		case commandrun.Spawn:
			return shellOutput{}, internal("spawn shell: " + runErr.Error())
		case commandrun.Timeout:
			return shellOutput{}, internal(fmt.Sprintf("shell command timed out after %ds (killed)", int64(timeout/time.Second)))
		default:
			return shellOutput{}, internal("shell: " + runErr.Error())
		}
	}
	return out, e
}
func shellReport(name, command string, out shellOutput) string {
	code := "signal"
	if out.Code != nil {
		code = fmt.Sprint(*out.Code)
	}
	return fmt.Sprintf("# %s\n\nShell command exited with status `%s`.\n\n---\n\n## Command\n\n```sh\n%s\n```\n\n## stdout\n\n```\n%s\n```\n\n## stderr\n\n```\n%s\n```\n", name, code, command, strings.TrimRightFunc(rustutf8.Lossy(out.Stdout), func(r rune) bool { return strings.TrimSpace(string(r)) == "" }), strings.TrimRightFunc(rustutf8.Lossy(out.Stderr), func(r rune) bool { return strings.TrimSpace(string(r)) == "" }))
}
func (s *ScheduledService) executeShell(ctx context.Context, task ScheduledTask, cwd string) executionResult {
	var confine *shellArgv
	if policy := s.o.Manager.ProcessSandboxPolicy(ctx, "shell", cwd); policy != nil {
		cache := filepath.Join(os.TempDir(), "otto-agent-cache", "scheduled-"+task.ID)
		if home, ok := os.LookupEnv("HOME"); ok {
			sandbox.SeedAgentCache(cache, home, os.LookupEnv)
		}
		env := sandbox.AgentCacheEnv(cache)
		args := []string{}
		for _, kv := range env {
			args = append(args, kv[0]+"="+kv[1])
		}
		args = append(args, "/bin/sh", "-c", task.Prompt)
		program, argv := policy.Wrap("/usr/bin/env", args)
		confine = &shellArgv{program, argv}
	}
	maxAttempts := int64(6)
	if task.MaxRetries < 5 {
		maxAttempts = max(1, task.MaxRetries+1)
	}
	var out shellOutput
	var e error
	attempts := int64(0)
	backoff := []time.Duration{3 * time.Second, 10 * time.Second, 20 * time.Second}
	for i := int64(0); i < maxAttempts; i++ {
		attempts++
		out, e = runShellOnce(ctx, task.Prompt, cwd, 300*time.Second, confine)
		if e == nil && out.Success {
			break
		}
		if ctx.Err() != nil {
			return executionResult{Failure: ctx.Err(), Attempts: attempts, Canceled: true}
		}
		if i+1 < maxAttempts && !scheduledSleep(ctx, backoff[min(int(i), len(backoff)-1)]) {
			return executionResult{Failure: ctx.Err(), Attempts: attempts, Canceled: true}
		}
	}
	if e != nil {
		return executionResult{Failure: e, Attempts: attempts}
	}
	report := shellReport(task.Name, task.Prompt, out)
	if !out.Success {
		code := "signal"
		if out.Code != nil {
			code = fmt.Sprint(*out.Code)
		}
		return executionResult{Failure: internal(fmt.Sprintf("shell command exited with %s after %d attempt(s)", code, attempts)), Report: &report, Attempts: attempts}
	}
	return executionResult{Report: &report, Attempts: attempts}
}
