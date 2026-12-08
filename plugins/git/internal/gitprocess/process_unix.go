//go:build unix

package gitprocess

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// ConfigureCancellation keeps local Git children within a killable process group.
func ConfigureCancellation(cmd *exec.Cmd) {
	if os.Getenv("OTTO_GIT_IN_WORKER_GROUP") == "1" {
		// The host owns the group. Keep CommandContext's direct child cancellation.
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
