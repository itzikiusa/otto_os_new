//go:build linux

package scripts

import (
	"errors"
	"os/exec"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// WNOWAIT observes status while retaining the owned zombie/PID until Run.Wait.
// Unlike pidfd_open this also works on older supported Linux kernels.
func observeExit(command *exec.Cmd) (<-chan error, func(), error) {
	ready := make(chan error, 1)
	stop, joined := make(chan struct{}), make(chan struct{})
	var once sync.Once
	go func() {
		defer close(joined)
		timer := time.NewTicker(10 * time.Millisecond)
		defer timer.Stop()
		for {
			var info unix.Siginfo
			err := unix.Waitid(unix.P_PID, command.Process.Pid, &info, unix.WEXITED|unix.WNOHANG|unix.WNOWAIT, nil)
			if err != nil && !errors.Is(err, unix.EINTR) {
				ready <- err
				return
			}
			if err == nil && info.Signo != 0 {
				ready <- nil
				return
			}
			select {
			case <-stop:
				return
			case <-timer.C:
			}
		}
	}()
	return ready, func() { once.Do(func() { close(stop) }); <-joined }, nil
}
