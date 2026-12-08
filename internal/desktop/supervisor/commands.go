package supervisor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
)

type CommandResult struct {
	Success        bool
	Stdout, Stderr string
}
type CommandRunner interface {
	Run(context.Context, ...string) (CommandResult, error)
}
type CommandRunnerFunc func(context.Context, ...string) (CommandResult, error)

func (f CommandRunnerFunc) Run(ctx context.Context, args ...string) (CommandResult, error) {
	return f(ctx, args...)
}

type nativeCommands struct{ target, domain, plist string }

func newNativeCommands(uid uint32, label, plist string) (CommandRunner, error) {
	if runtime.GOOS != "darwin" {
		return nil, errors.New("installed launchd supervisor requires macOS")
	}
	domain := "gui/" + strconv.FormatUint(uint64(uid), 10)
	return &nativeCommands{domain + "/" + label, domain, plist}, nil
}
func (r *nativeCommands) Run(ctx context.Context, args ...string) (CommandResult, error) {
	valid := len(args) == 2 && ((args[0] == "print" || args[0] == "bootout" || args[0] == "kickstart") && args[1] == r.target)
	valid = valid || (len(args) == 3 && args[0] == "kickstart" && args[1] == "-k" && args[2] == r.target)
	valid = valid || (len(args) == 3 && args[0] == "bootstrap" && args[1] == r.domain && args[2] == r.plist)
	if !valid {
		return CommandResult{}, errors.New("launchd command outside captured supervisor authority")
	}
	command := exec.CommandContext(ctx, "/bin/launchctl", args...)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	result := CommandResult{Success: err == nil, Stdout: stdout.String(), Stderr: stderr.String()}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return result, nil
	}
	if err != nil {
		return result, fmt.Errorf("launchctl: %w", err)
	}
	return result, nil
}
