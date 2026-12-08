//go:build darwin || linux

package product

import (
	"os/exec"
	"otto/internal/processidentity"
	"syscall"
)

func blenderConfigureChild(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func blenderStopChild(cmd *exec.Cmd) error {
	return blenderRetireOwned(func() error {
		_, err := processidentity.ObserveChildUnreaped(processidentity.PID(cmd.Process.Pid))
		return err
	}, func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}, cmd.Process.Kill)
}
