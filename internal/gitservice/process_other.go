//go:build !darwin && !linux

package gitservice

import "os/exec"

func killProcessGroup(command *exec.Cmd) error      { return command.Process.Kill() }
func terminateProcessGroup(command *exec.Cmd) error { return command.Process.Kill() }

func configureProcessGroup(*exec.Cmd) {}
