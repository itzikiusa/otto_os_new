//go:build unix

package sshdriver

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

func configureProbeProcess(cmd *exec.Cmd) {
	// Own only this probe process group, including transient ProxyCommands.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

func probeExitStatus(state *os.ProcessState) string {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		signal := status.Signal()
		names := map[syscall.Signal]string{
			syscall.SIGHUP: "SIGHUP", syscall.SIGINT: "SIGINT", syscall.SIGQUIT: "SIGQUIT",
			syscall.SIGKILL: "SIGKILL", syscall.SIGPIPE: "SIGPIPE", syscall.SIGTERM: "SIGTERM",
		}
		if name := names[signal]; name != "" {
			return fmt.Sprintf("signal: %d (%s)", signal, name)
		}
		return fmt.Sprintf("signal: %d", signal)
	}
	return defaultExitStatus(state)
}
