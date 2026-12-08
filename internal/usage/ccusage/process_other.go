//go:build !darwin && !linux && !freebsd && !netbsd && !openbsd && !dragonfly

package ccusage

import (
	"fmt"
	"os/exec"
)

func prepareProcess(cmd *exec.Cmd) {}
func sourceExitStatus(cmd *exec.Cmd) string {
	return fmt.Sprintf("exit status: %d", cmd.ProcessState.ExitCode())
}
