//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package ccusage

import (
	"fmt"
	"os/exec"
	"syscall"
)

func prepareProcess(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func sourceExitStatus(cmd *exec.Cmd) string {
	if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		signal := status.Signal()
		name := ""
		switch signal {
		case syscall.SIGHUP:
			name = "SIGHUP"
		case syscall.SIGINT:
			name = "SIGINT"
		case syscall.SIGQUIT:
			name = "SIGQUIT"
		case syscall.SIGILL:
			name = "SIGILL"
		case syscall.SIGABRT:
			name = "SIGABRT"
		case syscall.SIGFPE:
			name = "SIGFPE"
		case syscall.SIGKILL:
			name = "SIGKILL"
		case syscall.SIGSEGV:
			name = "SIGSEGV"
		case syscall.SIGPIPE:
			name = "SIGPIPE"
		case syscall.SIGALRM:
			name = "SIGALRM"
		case syscall.SIGTERM:
			name = "SIGTERM"
		case syscall.SIGTRAP:
			name = "SIGTRAP"
		case syscall.SIGBUS:
			name = "SIGBUS"
		case syscall.SIGUSR1:
			name = "SIGUSR1"
		case syscall.SIGUSR2:
			name = "SIGUSR2"
		case syscall.SIGCHLD:
			name = "SIGCHLD"
		case syscall.SIGCONT:
			name = "SIGCONT"
		case syscall.SIGSTOP:
			name = "SIGSTOP"
		case syscall.SIGTSTP:
			name = "SIGTSTP"
		case syscall.SIGTTIN:
			name = "SIGTTIN"
		case syscall.SIGTTOU:
			name = "SIGTTOU"
		case syscall.SIGURG:
			name = "SIGURG"
		case syscall.SIGXCPU:
			name = "SIGXCPU"
		case syscall.SIGXFSZ:
			name = "SIGXFSZ"
		case syscall.SIGVTALRM:
			name = "SIGVTALRM"
		case syscall.SIGPROF:
			name = "SIGPROF"
		case syscall.SIGWINCH:
			name = "SIGWINCH"
		case syscall.SIGIO:
			name = "SIGIO"
		case syscall.SIGSYS:
			name = "SIGSYS"
		}
		text := fmt.Sprintf("signal: %d", signal)
		if name != "" {
			text += " (" + name + ")"
		}
		if status.CoreDump() {
			text += " (core dumped)"
		}
		return text
	}
	return fmt.Sprintf("exit status: %d", cmd.ProcessState.ExitCode())
}
