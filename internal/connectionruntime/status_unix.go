//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly

package connectionruntime

import (
	"fmt"
	"os"
	"syscall"
)

func processSignal(p *os.ProcessState) string {
	s, ok := p.Sys().(syscall.WaitStatus)
	if !ok || !s.Signaled() {
		return ""
	}
	names := map[syscall.Signal]string{syscall.SIGHUP: "SIGHUP", syscall.SIGINT: "SIGINT", syscall.SIGQUIT: "SIGQUIT", syscall.SIGILL: "SIGILL", syscall.SIGABRT: "SIGABRT", syscall.SIGFPE: "SIGFPE", syscall.SIGKILL: "SIGKILL", syscall.SIGSEGV: "SIGSEGV", syscall.SIGPIPE: "SIGPIPE", syscall.SIGALRM: "SIGALRM", syscall.SIGTERM: "SIGTERM", syscall.SIGUSR1: "SIGUSR1", syscall.SIGUSR2: "SIGUSR2", syscall.SIGBUS: "SIGBUS", syscall.SIGTRAP: "SIGTRAP", syscall.SIGSYS: "SIGSYS", syscall.SIGXCPU: "SIGXCPU", syscall.SIGXFSZ: "SIGXFSZ"}
	text := fmt.Sprintf("signal: %d", s.Signal())
	if name := names[s.Signal()]; name != "" {
		text += " (" + name + ")"
	}
	if s.CoreDump() {
		text += " (core dumped)"
	}
	return text
}
