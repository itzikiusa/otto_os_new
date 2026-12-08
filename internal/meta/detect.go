package meta

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Runner treats a nonzero process exit as an error and returns only stdout,
// matching the source probes. nullInput applies only to the login-shell probe.
type Runner interface {
	Run(context.Context, string, []string, bool) ([]byte, error)
}

type ProcessRunner struct{}

func (ProcessRunner) Run(ctx context.Context, program string, args []string, nullInput bool) ([]byte, error) {
	command := exec.CommandContext(ctx, program, args...)
	// Descendants may retain stdout after a timed-out parent is killed. Bound
	// pipe draining as well, so a probe cannot outlive its deadline indefinitely.
	command.WaitDelay = 10 * time.Millisecond
	if nullInput {
		input, err := os.Open(os.DevNull)
		if err != nil {
			return nil, err
		}
		defer input.Close()
		command.Stdin = input
	}
	return command.Output()
}

type Detector struct {
	runner Runner
	lookup func(string) (string, bool)
}

func NewDetector(runner Runner, lookup func(string) (string, bool)) *Detector {
	if runner == nil {
		runner = ProcessRunner{}
	}
	if lookup == nil {
		lookup = os.LookupEnv
	}
	return &Detector{runner: runner, lookup: lookup}
}

func (d *Detector) Detect(ctx context.Context, name, program string) ToolStatus {
	result := ToolStatus{Name: name}
	_, err := d.run(ctx, 2*time.Second, "which", []string{program}, false)
	result.Found = err == nil
	builtinName := isDetectedTool(name) && program == name
	if !result.Found && !builtinName && !strings.Contains(program, "/") {
		result.Found = d.shellKnows(ctx, program)
	}
	if result.Found && isDetectedTool(name) {
		if stdout, err := d.run(ctx, 2*time.Second, program, []string{"--version"}, false); err == nil {
			text := strings.ToValidUTF8(string(stdout), "\uFFFD")
			line, _, _ := strings.Cut(text, "\n")
			if line = strings.TrimSpace(line); line != "" {
				result.Version = &line
			}
		}
	}
	return result
}

func (d *Detector) shellKnows(ctx context.Context, program string) bool {
	shell, ok := d.lookup("SHELL")
	if !ok || strings.TrimSpace(shell) == "" {
		shell = "/bin/zsh"
	}
	_, err := d.run(ctx, 5*time.Second, shell, []string{"-ilc", `command -v "$1" >/dev/null`, "otto-probe", program}, true)
	return err == nil
}

func (d *Detector) run(parent context.Context, limit time.Duration, program string, args []string, nullInput bool) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	return d.runner.Run(ctx, program, args, nullInput)
}
func isDetectedTool(name string) bool {
	for _, tool := range detectedTools {
		if tool == name {
			return true
		}
	}
	return false
}
