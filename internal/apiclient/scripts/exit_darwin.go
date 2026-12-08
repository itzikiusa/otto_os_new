//go:build darwin

package scripts

import (
	"errors"
	"os/exec"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// Kqueue observes the owned child's exit without reaping it. The Run goroutine
// alone calls Wait, so timeout/cancel can never signal a recycled process group.
func observeExit(command *exec.Cmd) (<-chan error, func(), error) {
	ready := make(chan error, 1)
	descriptor, err := unix.Kqueue()
	if err != nil {
		return nil, nil, err
	}
	unix.CloseOnExec(descriptor)
	change := unix.Kevent_t{Ident: uint64(command.Process.Pid), Filter: unix.EVFILT_PROC, Flags: unix.EV_ADD | unix.EV_ONESHOT, Fflags: unix.NOTE_EXIT}
	if _, err = unix.Kevent(descriptor, []unix.Kevent_t{change}, nil, nil); err != nil {
		_ = unix.Close(descriptor)
		// An already-exited child may reject a late registration. No other owner
		// has called Wait, so its PID cannot have been recycled.
		if errors.Is(err, unix.ESRCH) {
			ready <- nil
			return ready, func() {}, nil
		}
		return nil, nil, err
	}
	stop, joined := make(chan struct{}), make(chan struct{})
	var once sync.Once
	go func() {
		defer close(joined)
		defer unix.Close(descriptor)
		events := make([]unix.Kevent_t, 1)
		for {
			select {
			case <-stop:
				return
			default:
			}
			timeout := unix.NsecToTimespec(int64(20 * time.Millisecond))
			count, err := unix.Kevent(descriptor, nil, events, &timeout)
			if errors.Is(err, unix.EINTR) {
				continue
			}
			if err != nil {
				ready <- err
				return
			}
			if count == 0 {
				continue
			}
			event := events[0]
			if event.Flags&unix.EV_ERROR != 0 {
				if unix.Errno(event.Data) == unix.ESRCH {
					ready <- nil
				} else {
					ready <- unix.Errno(event.Data)
				}
				return
			}
			if event.Filter == unix.EVFILT_PROC && event.Fflags&unix.NOTE_EXIT != 0 {
				ready <- nil
				return
			}
		}
	}()
	return ready, func() { once.Do(func() { close(stop) }); <-joined }, nil
}
