//go:build linux

package processidentity

import (
	"golang.org/x/sys/unix"
	"syscall"
)

// ObserveChildUnreaped never consumes status. Nil error proves this caller's
// original child is still unreaped; true means exited, false means running.
func ObserveChildUnreaped(pid PID) (bool, error) {
	if pid == 0 {
		return false, syscall.EINVAL
	}
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, int(pid), &info, unix.WEXITED|unix.WNOWAIT|unix.WNOHANG, nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return false, err
		}
		return info.Signo != 0, nil
	}
}
