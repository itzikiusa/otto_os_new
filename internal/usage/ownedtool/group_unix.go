//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package ownedtool

import (
	"os/exec"
	"syscall"
)

func killGroup(cmd *exec.Cmd) error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
