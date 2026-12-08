//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package scripts

import (
	"fmt"
	"golang.org/x/sys/unix"
	"os/exec"
	"syscall"
)

func prepareProcess(command *exec.Cmd) { command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func killProcess(command *exec.Cmd)    { _ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL) }
func sourceExitStatus(command *exec.Cmd) string {
	if command.ProcessState == nil {
		return "unknown process status"
	}
	status, ok := command.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		return fmt.Sprintf("exit status: %d", command.ProcessState.ExitCode())
	}
	result := fmt.Sprintf("signal: %d", status.Signal())
	if name := unix.SignalName(status.Signal()); name != "" {
		result += " (" + name + ")"
	}
	if status.CoreDump() {
		result += " (core dumped)"
	}
	return result
}
