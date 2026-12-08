//go:build darwin || linux

package gitcmd

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// ConfigureCancellation owns the context command on this platform.
func ConfigureCancellation(cmd *exec.Cmd) {
	// A private process group prevents a cancelled git operation from leaving its
	// helper processes behind, without signaling the daemon's own process group.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
