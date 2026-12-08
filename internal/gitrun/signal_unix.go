//go:build darwin || linux

package gitrun

import (
	"errors"
	"os/exec"
	"syscall"
)

func configureGroup(cmd *exec.Cmd) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	if !cmd.SysProcAttr.Setpgid || cmd.SysProcAttr.Pgid != 0 || cmd.SysProcAttr.Setsid {
		return errors.New("gitrun requires its original private child group")
	}
	return nil
}

// Only childLease.retire may call this, behind original-child fences.
func killGroup(cmd *exec.Cmd) error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
